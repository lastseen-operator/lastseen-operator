# 005. Zero-secret rule and its enforcement

- Status: Accepted
- Date: 2026-12-04
- Deciders: Varun Nair (sole maintainer)

## Context
The operator must never put secret values into custom resources, status, logs, Events, errors, metrics, test output or documentation. Redaction by pattern is imperfect, so it cannot be the main control.

## Decision
1. The rule: only Secret names and non-secret key identifiers may appear anywhere.
2. Primary controls, in order of strength: the operator has no access to application Secrets (ADR 001); the API has no free-form fields that could carry a value (ADR 002, 004); text written to status and Events comes from fixed templates, never from provider output.
3. Redaction is defence in depth. internal/redact keeps a registry of secret values the process holds (for example the audit credential read from its own namespace, and any token a provider adapter obtains) and removes them, and common encodings of them, from log output, error text, Event messages and status reasons.
4. Registering fails closed. Register rejects a secret shorter than 8 bytes (ErrTooShort), one with fewer than 4 distinct bytes (ErrLowEntropy), and one whose encoded form lies inside the redaction marker (ErrCollidesWithMarker). A caller that gets any of these errors must stop using that credential and report the fixed reason code CredentialNotRedactable. It must never continue without redaction.
5. Forms removed: the raw value; JSON-escaped (with and without HTML escaping); Go-quoted; URL query and path escaped; hex in both cases; the decimal byte list that fmt prints for a byte slice; base64 (standard and URL alphabets, padded and unpadded) including the characters that stay the same when the value sits inside a larger base64 blob.
6. Text is redacted first and clipped second, so a secret cut in half by a length limit cannot survive as a prefix.
7. Log output goes through a wrapping log sink that sanitizes at emit time, so a secret registered after a logger was built is still removed. Non-numeric values are converted to text before the inner sink sees them, so the inner sink cannot serialise a struct around the sanitizer.
8. Tests: tables for every form, a property test for base64 inside random blobs, a concurrency test under the race detector, a refcount test, and a fuzz test with committed seeds. The provider conformance suite plants a canary secret and fails if it appears anywhere.

## Consequences
- A credential that is too short or too repetitive blocks the operator. This is deliberate, and the reason text tells the user to use a longer, more varied credential.
- Redacting a base64 core leaves one to three boundary characters visible, which leaks a few bits.
- Redaction can remove ordinary text that equals a registered value.
- Numeric log values are not redacted, and neither are split, compressed or hashed copies. These limits are listed in docs/THREAT_MODEL.md.
- Registered secrets live in process memory.

## Alternatives
- Pattern-based secret detection: rejected, too many false positives and negatives.
- Logging hashes of values: rejected, adds an offline-guessing oracle for low-entropy secrets.
- No redaction, rely on access limits alone: rejected, one logging mistake would leak.
- Scanning only in CI: kept as a later addition, it cannot catch runtime values.
