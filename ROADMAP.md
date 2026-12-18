# Roadmap

This document outlines the planned milestones for `lastseen-operator`.

> **Dates are targets, not commitments.** Priorities and timelines adjust based on security reviews, benchmark findings, and community feedback. Any CRD schema change or lifting of the v0.x advisory-only invariant requires an accepted ADR in [docs/adr/](docs/adr/README.md) first.

## Milestones

### v0.1 — Advisory Foundation (Target: Q1 2027)

- Read-only Kubernetes consumer discovery across 6 workload kinds (`Deployment`, `StatefulSet`, `DaemonSet`, `Job`, `CronJob`, `Pod`) via pod templates only.
- Rollout verification (`rolledToNewCredential`) and observation window tracking (`minObservationWindow`, `scheduleSlackPercent`).
- Fail-closed `Blocked` / `SafeToRevoke` verdict engine with confidence tiers (`High`, `Medium`, `Low`), fixed-template reason codes, and versioned output schema.
- Prometheus metrics, `kstatus`-compatible conditions, and shadow-mode reporting (`--shadow-mode=true` by default).
- Read-only `kubectl-lastseen` CLI (`scan`, `report`, `version`).
- Admission-validated `v1alpha1` CRDs (`CredentialRotation`, `ProviderConfig`), Helm chart, and reproducible Kind quickstart.

### v0.2 — PostgreSQL Evidence Adapter & Falsification Benchmark (Target: Q1 2027)

- Read-only PostgreSQL `pg_stat_activity` evidence adapter enforcing TLS (`require`, `verify-ca`, `verify-full`), read-only transactions, and statement timeouts.
- Fail-closed `pg_read_all_stats` membership preflight check (`PreflightOK: false` -> `Blocked`).
- `SIGKILL`-durable sampling with inter-sample gap detection (`maxSampleGap = 2 * sampleInterval`) so controller restarts never treat unobserved time as idle.
- Published falsification benchmark (`make bench`) documenting both passing scenarios and known blind spots.

### v0.3 — Approval-Gated Revocation for PostgreSQL (Target: Q2 2027)

- Explicit human or policy-based approval workflow gated behind a new ADR.
- Controlled lifting of the v0.x unreachable-phase guard (`Revocable` and `Revoked`) **only** when approval policy is explicitly enabled and satisfied; advisory-only remains the default mode.
- Strict separation between read-only audit credentials and revocation credentials.

### v0.4 — Multi-Provider Expansion (Target: Q3 2027)

- Read-only AWS IAM provider adapter (`GetAccessKeyLastUsed` / CloudTrail evidence).
- First community-contributed provider adapter built against the provider interface ([docs/WRITING_A_PROVIDER.md](docs/WRITING_A_PROVIDER.md), [ADR-004](docs/adr/004-provider-adapter-interface.md)).

### v1beta1 — API Graduation (Target: Q4 2027)

- Graduate `CredentialRotation` and `ProviderConfig` from `v1alpha1` to `v1beta1` with a tested conversion and migration path.
- Gated on published benchmark results, external security review, and production feedback from design partners.

## Explicit Non-Goals

Lastseen will **never**:

- **Store or emit secret values:** No credential material will ever appear in CRD specs, status fields, logs, Kubernetes Events, error messages, metrics, notifications, or documentation.
- **Replace secret managers or rotation engines:** Lastseen is not a replacement for HashiCorp Vault, External Secrets Operator, AWS Secrets Manager, or cert-manager. It complements them by gating the revocation step with usage evidence.
- **Guess on missing evidence:** Missing, failed, throttled, or incomplete evidence will always fail closed (`Blocked`), never silently default to `SafeToRevoke`.
- **Mutate application workloads or application Secrets:** Discovering consumers and reading usage evidence will remain strictly read-only.
