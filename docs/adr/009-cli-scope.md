# 009. Read-only CLI scope and exit semantics

- Status: Accepted
- Date: 2026-12-05
- Related: ADR-005, ADR-007, ADR-008, C2, C4, C5, C6, C7, C9

## Context
Operators need a fast 60-second CLI scan (`lastseen scan --namespace NS --secret NAME`) that runs safely on production clusters with read-only RBAC and never overclaims safety (C4, C6, C7).

## Decision
1. **Strictly read-only (C4):** Uses a narrow `ReadOnlyReader` exposing only `Get` and `List` (never `Create`, `Update`, `Patch`, or `Delete`).
2. **User kubeconfig & single-namespace scope:** Requires `--namespace` (`-n`); never performs cluster-wide `List` queries.
3. **Zero Secret reads by default:** Inspects workload `PodSpec` templates only (`internal/discovery`).
4. **Opt-in `--check-keys`:** Performs a single `GET` on the target Secret and outputs **key names only** (never values; verified by sentinel-value test, ADR-005).
5. **Deterministic exit codes (C5, C6):** `0` = no known consumers/blockers and scan complete; `2` = consumers/blockers found OR scan incomplete (truncated at 500 or RBAC denied); `1` = execution error.
6. **Explicit blind-spot output (C6, C9):** Never prints the word `safe`. Exit `0` prints `No known consumers found. This is not a safety claim.` plus the blind-spot list. Supports human text and `--output json` (`schemaVersion: "v1"`).
7. **Zero telemetry & zero direct DB connections (C7):** Communicates only with the configured Kubernetes API server.

## Consequences
- Safe to run on production with namespace-scoped read-only RBAC; exit `2` prevents accidental automation progression on incomplete scans.

## Alternatives
- **Direct PostgreSQL connection in CLI:** Rejected to keep DB audit credentials isolated in the operator (ADR-003).
- **Exit `0` when consumers exist:** Rejected to prevent unsafe scripting.
