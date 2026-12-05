# 010. Operator-level notifications and stateless shadow-mode report

- Status: Accepted
- Date: 2026-12-05
- Related: ADR-003, ADR-005, ADR-008, C2, C4, C5, C7, C9

## Context
Teams adopt Lastseen in shadow mode before acting on verdicts. Allowing tenant `CredentialRotation` CRs to specify webhook URLs would expose the operator to SSRF and confused-deputy attacks.

## Decision
1. **Operator-level sink configuration only:** Generic JSON webhook and Slack incoming-webhook sinks are configured exclusively via operator flags (`--notify-secret=<name>`, `--notify-secret-key=<key>`, `--notify-format=json|slack`) reading a Secret in `POD_NAMESPACE` (ADR-003).
2. **Webhook URL treated as a secret (ADR-005):** Never logged or written to Events/status; Go `*url.Error` values are unwrapped and replaced with a fixed message (verified by sentinel-URL test).
3. **Sanitized fixed payload:** Includes only `verdictSchemaVersion`, CR `namespace`, `name`, `gateVerdict.decision`, `gateVerdict.confidence`, `reasonCodes`, `eligibleAt`, and `consumerCount`.
4. **Deduplication & rate limiting:** Fires only when `status.verdictHash` (ADR-008) changes (with `24h` resend TTL), bounded by a global token bucket (`10/min`, burst `3`).
5. **Dial-time SSRF hardening:** HTTPS only, no redirects, capped body read (4 KiB), and `net.Dialer.Control` blocking loopback, link-local (`169.254.169.254`), and RFC1918 private IPs at dial time unless `--notify-allow-private-ips` is set. Best-effort isolation never alters verdicts (C5).
6. **Stateless shadow-mode report (`lastseen shadow-report`):** Summarizes current `CredentialRotation` `.status` objects with no web UI (C2) and no external history store; outage-prevention claims rely on the reproducible benchmark (C9).

## Consequences
- Eliminates tenant-controlled SSRF and persists deduplication state across restarts via `status.verdictHash`.

## Alternatives
- **Webhook URL on `CredentialRotationSpec`:** Rejected due to SSRF/confused-deputy risk.
- **Persistent history database:** Rejected to keep v0.2 stateless.
