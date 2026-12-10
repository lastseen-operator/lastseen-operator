# Threat Model — lastseen-operator

## PostgreSQL Monitoring Role & `AdminSecretRef` Security Posture

`ProviderConfig.spec.adminSecretRef` MUST reference a dedicated, monitoring-only PostgreSQL role — **never** a superuser, database owner, or DDL/DML role.

* **Minimum required grants:** `LOGIN`, `CONNECT` on the target database, and membership in the built-in `pg_read_all_stats` role (`GRANT pg_read_all_stats TO <monitor_role>`).
* **Why `pg_read_all_stats` is mandatory (fail-closed preflight):** Without `pg_read_all_stats`, PostgreSQL silently omits or masks other roles' rows in `pg_stat_activity`. Treating an empty result set as "not used" would produce a false `SafeToRevoke` verdict while workloads still hold active connections. The adapter executes `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER')` before reading any session rows and fails closed (`PreflightOK: false`, `ErrUnauthorized` / `LS-EVIDENCE-UNAVAILABLE`) if membership is absent.
* **Read-only and transport enforcement:** Every adapter connection sets `default_transaction_read_only = on` and `statement_timeout = 3000`, defaults to `sslmode = verify-full` (rejecting plaintext modes), zeroes credential byte slices on `New()`, and restricts queries to `usename`, `state`, `backend_start`, `xact_start`, and `host(client_addr)` — never reading SQL text (`query`) or application labels.
* **Blast radius if `AdminSecretRef` is compromised:** An attacker who exfiltrates the monitoring secret can only read session metadata in `pg_stat_activity` over TLS; they cannot mutate schema, read application tables, alter roles, or rotate credentials.

## Short-Lived Connection Blind Spot (`pg_stat_activity` Point-in-Time Sampling)

`pg_stat_activity` is a point-in-time snapshot of live backend processes, not an authentication audit log.

* **Sampling gap for bursty clients:** A client that opens a TCP connection, authenticates with the old role, runs a sub-second query, and disconnects entirely between two 15-second sample ticks will not appear in `pg_stat_activity` at either tick.
* **Mitigation for periodic/inferred consumers (`CronJob`):** Because scheduled batch jobs often connect briefly on a fixed cadence, inferred `CronJob` consumers require either an observed execution after credential distribution or an observation window of at least `schedule * slack` (configured via `ScheduleSlackPercent`) before the controller considers the old credential unused.
* **Controller restart & gap detection (`SIGKILL` durability):** Status timestamps are persisted across reconciles so that if the operator pod is killed or stalled mid-window, any inter-sample gap exceeding `maxSampleGap = 2 * sampleInterval` is detected on recovery. Unobserved time is never treated as idle; the controller fails closed and refuses to advance to `SafeToRevoke` until a continuous, gap-free observation window completes.
