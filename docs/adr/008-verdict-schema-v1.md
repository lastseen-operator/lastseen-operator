# 008. Verdict schema v1 and additive status fields

- Status: Accepted
- Date: 2026-12-05
- Related: ADR-002, ADR-006, ADR-007, ADR-009, ADR-010, C1, C5, C6, C8, C9

## Context
`CredentialRotationStatus` already defines `gateVerdict` (`decision`, `confidence`, `reasons`, `assumptions`, `evaluatedAt`) and `rolledAt`. We standardize canonical `LS-*` reason codes, a bounded missing-evidence vocabulary, confidence mapping aligned with ADR-006, and minimal additive status fields (C1, C5, C8).

## Decision
1. **Canonical blocking reason codes (`GateVerdict.Reasons[].Code`):** Any active code forces `gateVerdict.decision = Blocked` (C5). Precedence order: `LS-OLD-CREDENTIAL-ACTIVE` > `LS-UNATTRIBUTED-CLIENT` > `LS-AMBIGUOUS-ATTRIBUTION` > `LS-CONSUMER-UNROLLED` > `LS-CONSUMER-INFERRED-UNVERIFIED` > `LS-EXTERNALLY-MANAGED` > `LS-EVIDENCE-UNAVAILABLE` > `LS-WINDOW-NOT-ELAPSED`.
2. **Bounded missing-evidence vocabulary:** `PROVIDER_UNREACHABLE`, `SAMPLER_PRIVILEGE_MISSING`, `SAMPLING_GAP`, `INSUFFICIENT_SAMPLES`, `UNSUPPORTED_ROTATION_MODE`, `CONSUMER_SCAN_TRUNCATED`, `CONSUMER_SCAN_FAILED`.
3. **Confidence mapping (extending ADR-006):**
   - `Low` (`Blocked`): Any error/timeout/missing privilege (`LS-EVIDENCE-UNAVAILABLE`), K8s-only scan without provider coverage, or active session/attribution/unrolled-consumer blocker.
   - `Medium` (`Blocked`): Provider reachable with `pg_read_all_stats` verified and zero active old-role sessions seen, but capped by `LS-WINDOW-NOT-ELAPSED`, `LS-CONSUMER-INFERRED-UNVERIFIED`, truncated consumers, or partial sampling coverage.
   - `High` (`SafeToRevoke`): Zero blocking codes; `pg_read_all_stats` preflight passed; continuous `15s` sampling across full `minObservationWindow` (plus CronJob slack) since `status.rolledAt` with zero gaps > `30s` and zero old-role sessions; consumer list complete and all edges `observed`.
4. **Minimal additive CRD status fields (Phase 1, C8):** `status.verdictSchemaVersion` (`v1`), `status.missingEvidence` (`[]string`, `maxItems=8`), `status.eligibleAt` (`*metav1.Time`), and `status.verdictHash` (`^[a-f0-9]{64}$`).

## Unverified Claims
- **U1:** Adding these four optional fields to `CredentialRotationStatus` preserves v1alpha1 compatibility and passes `envtest` admission validation (C8).

## Consequences
- Preserves compatibility with ADR-006 (`High` = `SafeToRevoke`; `Medium`/`Low` = `Blocked`) and enables restart-safe deduplication via `status.verdictHash`.

## Alternatives
- **Omit `confidence` on `Blocked` verdicts:** Rejected because ADR-006 and `.status.gateVerdict.confidence` printcolumn require `High`/`Medium`/`Low`.
- **Store raw session details in `.status`:** Rejected per ADR-005.
