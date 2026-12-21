# Roadmap

> Dates are targets, not commitments. One maintainer works on this project.

## Product contract

Lastseen is advisory only. It reports whether the evidence shows anything still using an old credential. It does not revoke, delete, alter or rotate credentials, and it does not edit workloads or Secrets. There is no revocation milestone, with or without approval.

The `Revocable` and `Revoked` phases remain in `v1alpha1` as reserved, unreachable values. Removing them is a schema change that needs an ADR.

## Milestones

### v0.1: Advisory foundation (Q1 2027)

- Consumer discovery from pod templates, rollout checks and observation windows.
- Fail-closed verdicts with confidence tiers and reason codes.
- End-to-end `spec.keyMapping` enforcement.
- Read-only `kubectl-lastseen` CLI, Helm chart and Kind quickstart.

### v0.2: PostgreSQL evidence (Q1 2027)

- Read-only `pg_stat_activity` adapter with TLS and a `pg_read_all_stats` preflight.
- Sampling gap detection across restarts and outages.
- Published falsification benchmark, including known false-safe cases.

### v0.3: Fewer false go-aheads (Q2 2027)

- Block on any open session of the old role, however long it has been idle, as ADR-007 specifies. Exit criterion: zero false-safe results in the stale idle benchmark variant.
- Evaluate a second evidence source for connections shorter than the sampling interval.
- External review of the threat model.

### v0.4: Second provider (Q3 2027)

- Read-only AWS IAM adapter, with its delay and coverage limits documented.

### v1beta1: API graduation (Q4 2027)

- Tested conversion and migration from `v1alpha1`, gated on benchmark results and external review.

## Non-goals

- Revoking or rotating credentials.
- Replacing a secret manager or rotation engine.
- Editing application workloads or Secrets.
- Storing or emitting secret values.
- Treating missing or incomplete evidence as non-use.

Changes to the CRD schema or to this contract need an ADR first. See [docs/adr](docs/adr/README.md).
