# 007. PostgreSQL evidence model for old-credential usage

- Status: Accepted
- Date: 2026-12-05
- Related: ADR-000, ADR-003, ADR-004, ADR-005, ADR-006, ADR-008

## Context
Lastseen's cluster-side scanner (`internal/discovery`) finds workloads that reference a Secret in a `PodSpec`, but cannot observe off-cluster clients, direct Kubernetes API readers, or pooled database sessions (`docs/ARCHITECTURE.md`). Provider-side evidence from PostgreSQL (`ProviderConfig.spec.type == "postgresql"`) is required to corroborate whether `spec.target.identity` (the retiring database role) is still in active use.

PostgreSQL's built-in session view `pg_stat_activity` is a **point-in-time snapshot** of live backends with no connection history. Mode A (dual-role) uses distinct DB roles (`spec.target.identity` = old role); Mode B (same-role password change) has no password-version column in `pg_stat_activity`.

## Decision
1. **v0.2 supports Mode A only.** Mode B returns `LS-EVIDENCE-UNAVAILABLE` (`UNSUPPORTED_ROTATION_MODE`), keeping the verdict `Blocked` (C5, C9).
2. **Mode A positive-use definition:** Active usage is detected whenever `pg_stat_activity` contains a row with `backend_type = 'client backend'`, `usename = <spec.target.identity>`, and `pid <> pg_backend_pid()`. Any match emits `LS-OLD-CREDENTIAL-ACTIVE` (`Blocked`).
3. **Absence is never proof on its own.** Zero observed rows across samples means only not observed during sampling. Reconciling with ADR-006, continuous sampling across `spec.revocationPolicy.minObservationWindow` (starting at `status.rolledAt`, adjusted by `scheduleSlackPercent` for CronJobs) with zero gaps exceeding 2x the `15s` sampling interval is required alongside zero active sessions to reach `High` confidence (`SafeToRevoke`).
4. **Sampler role requirements (`AdminSecretRef` per ADR-003):** Dedicated monitoring role distinct from `spec.target.identity`, granted `pg_read_all_stats`. Preflight check via `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER') OR usesuper FROM pg_user WHERE usename = current_user;`; if false or errored, fail closed with `LS-EVIDENCE-UNAVAILABLE` (`SAMPLER_PRIVILEGE_MISSING`). Connection sets `default_transaction_read_only = on` and executes `SELECT` only (C4). Driver errors are sanitized via `internal/redact` (ADR-005).
5. **No sensitive session details in status:** `client_addr`, `application_name`, and `query` are never stored in CR status or events.
6. **Attribution codes:** Unmapped old-role sessions yield `LS-UNATTRIBUTED-CLIENT`; sessions behind NAT, proxy, or pooler yield `LS-AMBIGUOUS-ATTRIBUTION`. Both block revocation.

## Unverified Claims
- **U1:** Roles granted `pg_read_all_stats` see `usename`, `client_addr`, `backend_start`, and `state` for all sessions across PostgreSQL 14-17 (verify in Phase 2).
- **U2:** `pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER')` works across PostgreSQL 14-17.

## Consequences
- Deterministic, read-only detection of live old-role sessions across PostgreSQL 14-17 (C1, C4).
- Connections shorter than the `15s` interval have `P ≈ min(1, d/T)` per sample (`docs/THREAT_MODEL.md`, C6, C9).
- Existing sessions survive `ALTER ROLE ... NOLOGIN` or password changes; terminating sessions is forbidden (C4).

## Alternatives
- **Mode B `backend_start` heuristic:** Rejected for v0.2 (C9).
- **`pg_stat_statements` counters:** Deferred to v0.3.
- **Server log scraping (`log_connections`):** Out of scope (ADR-004, C3).
