# lastseen-operator

[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/lastseen-operator/lastseen-operator/badge)](https://scorecard.dev/viewer/?uri=github.com/lastseen-operator/lastseen-operator)

The Scorecard badge shows a score only after `scorecard.yml` has run once on `main`.

**Advisory-only Kubernetes operator and read-only `kubectl` plugin (`kubectl-lastseen`) that checks whether an old database credential still has active consumers before you revoke it.**

`lastseen-operator` gathers evidence and reports it. It never revokes, deletes, or alters a provider credential, and it never mutates workloads or Secrets (v0.x advisory-only invariant).

## The 3 AM CronJob outage (why `lastseen-operator` exists)

You rotate a database password. The API Deployment moves to the new Secret, the dashboards stay green, and you revoke the old credential.

At 03:00 a CronJob nobody remembers starts, still reading the old Secret, and fails to authenticate. The failure is silent until a morning report is empty or a downstream job is missing data. Nothing in the rotation process told you that consumer existed.

`lastseen-operator` exists to surface that kind of leftover consumer before revocation, with the evidence and its limits stated plainly.

## 60-second CLI quickstart

Prerequisites: Go, `kubectl`, and access to a cluster (or `kind` for the demo).

```sh
make build-cli
./bin/kubectl-lastseen scan -n <namespace> --secret <old-secret-name> --check-keys
```

Put `bin/kubectl-lastseen` on your `PATH` to run it as `kubectl lastseen scan ...`.

Exit codes: `0` means no known consumers were found in the scanned scope, `2` means findings were reported.

### Try the demo

```sh
make demo          # creates a kind cluster, runs the scan before and after migration
make demo-clean    # deletes the kind cluster
./demo/3am-cronjob/run.sh --use-current-context   # use your active kubectl context instead of kind
```

`demo/3am-cronjob/` holds a `payments-api` Deployment (already on `db-creds-v2`) and a suspended `nightly-reconciler` CronJob that still reads `db-creds-v1`. `run.sh` creates both Secrets at runtime with random throwaway values; no Secret manifest is checked in.

1. **Step A** scans `db-creds-v1` and exits `2` because the CronJob still references it.
2. **Step B** migrates the CronJob to `db-creds-v2`.
3. **Step C** scans again and exits `0` with `NoKnownConsumers`.

### What a scan with findings looks like (exit 2)

The block below is the CLI's golden test file, `internal/cli/testdata/exit2_text.golden`, shown verbatim. It uses an example namespace (`payments`) and workload names; the demo prints the same structure with `lastseen-demo` and `nightly-reconciler`.

```text
Lastseen scan (read-only, advisory)
Namespace: payments
Secret: db-credentials
Result: ConsumersFound
Scan complete: yes
Consumers found: 2
  1. CronJob nightly (schedule "*/5 * * * *"; inferred link; references: env)
  2. Deployment api (inferred link; references: env)

Key check: not requested (use --check-keys). The Secret itself was not read.

Verdict: Blocked
Confidence: Low (an ordinal tier, not a probability)
Evaluated at: 2026-12-06T12:00:00Z
Verdict hash: d3e069f68584911485e69a228d775e7b96da40bfb07f1679a09d0664beafac40

What was found
  1. LS-CONSUMER-UNROLLED: At least one workload that reads this credential has not picked up the new one.
     Evidence: 2 workload(s) have not rolled to the new credential: CronJob payments/nightly, Deployment payments/api.
  2. LS-CONSUMER-INFERRED-UNVERIFIED: At least one workload is linked to this credential by inference, not by direct observation.
     Evidence: 2 workload(s) are linked by inference only: CronJob payments/nightly, Deployment payments/api.
  3. LS-EVIDENCE-UNAVAILABLE: Evidence needed to judge this credential is missing, failed, or incomplete.
     Evidence: Missing or incomplete evidence: No database provider evidence is configured, so only Kubernetes data is available.
  4. LS-WINDOW-NOT-ELAPSED: The observation window that starts at the rollout has not finished.
     Evidence: Observation window: the rollout time is not recorded, so the window has not started.

What evidence is missing
  None reported.

What to do next
  1. LS-CONSUMER-UNROLLED: Restart or redeploy the listed workloads so they load the new credential, record the rollout, then check again.
  2. LS-CONSUMER-INFERRED-UNVERIFIED: Confirm each listed link by hand or add direct observation, then check again.
  3. LS-EVIDENCE-UNAVAILABLE: Fix the problem named in the evidence (for example restore database access or the sampler permission), then check again.
  4. LS-WINDOW-NOT-ELAPSED: Wait until the window ends, then check again. Do not shorten the window.

Blind spots (limits of this check)
  - Clients outside the cluster (laptops, scripts, other clusters) are seen only if they connect to the database while sampling is running.
  - Sampling is periodic (every 15 seconds), so a connection shorter than the sampling interval can be missed.
  - A workload that uses the credential less often than the observation window may not be seen.
  - Consumers that read Secrets through the Kubernetes API at runtime, with no visible mount or reference, may not be discovered.
  - Copies of the credential in other systems (CI, vaults, config files) are not visible to this operator.
  - For irregular CronJob schedules (for example month-end), the period is measured from one pair of upcoming runs and may be shorter than the longest real gap.
  - This result is advisory evidence. It does not prove that revoking the old credential will cause no outage.
```

### What a clean scan looks like (exit 0)

Shown verbatim from `internal/cli/testdata/exit0_text.golden`. Note the blind spots are still listed: a clean result is a statement about what was observed, not a guarantee.

```text
Lastseen scan (read-only, advisory)
Namespace: payments
Secret: db-credentials
Result: NoKnownConsumers
Scan complete: yes
Consumers found: 0

Key check: not requested (use --check-keys). The Secret itself was not read.

No known consumers found. This is not a claim that revoking will cause no harm.

Blind spots (limits of this check)
  - Clients outside the cluster (laptops, scripts, other clusters) are seen only if they connect to the database while sampling is running.
  - Sampling is periodic (every 15 seconds), so a connection shorter than the sampling interval can be missed.
  - A workload that uses the credential less often than the observation window may not be seen.
  - Consumers that read Secrets through the Kubernetes API at runtime, with no visible mount or reference, may not be discovered.
  - Copies of the credential in other systems (CI, vaults, config files) are not visible to this operator.
  - For irregular CronJob schedules (for example month-end), the period is measured from one pair of upcoming runs and may be shorter than the longest real gap.
  - This result is advisory evidence. It does not prove that revoking the old credential will cause no outage.
```

## Architecture and security boundaries

```text
   kubectl-lastseen (CLI)               lastseen-operator (controller)

          |                                           |
          v                                           v
  ReadOnlyNamespaceClient  ----->  internal/discovery (workload inspection)

          |                                           |
          |                                           v
          |                         evidence (Kubernetes data, optional DB provider)

          |                                           |
          v                                           v
   internal/redact  <------------  internal/verdict (fail-closed verdict engine)
          |
          v
   text report / JSON (schemas/lastseen.scan.v1.schema.json)
```

- **Zero-secret boundary (ADR-005).** No secret values in CRD spec or status, logs, events, errors, test output, or docs. Only Secret names and non-secret key identifiers appear. `internal/redact` enforces this on output.
- **Read-only CLI (C4).** The CLI talks to the cluster through `ReadOnlyNamespaceClient`, which is scoped to one namespace and exposes no write operations.
- **Fail-closed verdicts (C5).** `internal/verdict` turns evidence into a verdict. Missing, failed, or incomplete evidence can only lower the outcome, never raise it.
- **Versioned output contract.** Machine-readable output follows `schemas/lastseen.scan.v1.schema.json`.
- **Advisory-only invariant.** The `Revocable` and `Revoked` phases exist in the API but are unreachable until an ADR approves a revocation milestone, and a test asserts this.

## Measured performance and quality gates

These figures were measured by the maintainer on a development VM. Reproduce them yourself before relying on them.

| Gate | Result | Reproduce |
| --- | --- | --- |
| Scan of 200 workloads | 14.3 ms/op (`BenchmarkScan200Workloads`) | `go test -run '^$' -bench BenchmarkScan200Workloads ./internal/cli/...` |
| CRD admission (CEL) validation | `envtest` against Kubernetes 1.37 | `make test` |
| Lint | `golangci-lint`: 0 issues | `make lint` |
| RBAC bounds | generated RBAC must not exceed ADR-001 | `hack/check-rbac.sh` |
| Vulnerabilities | `govulncheck` | `make vuln` |

## Status and honest blind spots

| Component | Status |
| --- | --- |
| `kubectl-lastseen` CLI | Shipped |
| `internal/discovery` | Shipped |
| `internal/verdict` | Shipped |
| `internal/redact` | Shipped |
| `schemas/lastseen.scan.v1.schema.json` | Shipped |
| Admission-validated CRDs (`CredentialRotation`, `ProviderConfig`, `v1alpha1`) | Shipped |
| Live PostgreSQL `pg_stat_activity` adapter (with `pg_read_all_stats` preflight) | In progress (v0.2) |
| Controller reconciliation | In progress (v0.2) |

`lastseen-operator` cannot see everything. It does not see clients outside the cluster unless they connect while sampling runs, connections shorter than the sampling interval, rarely-used credentials, runtime Secret reads through the Kubernetes API, or copies of the credential in other systems. Its result is advisory evidence and does not prove that revoking a credential will cause no outage.

- Reason codes: [docs/REASON_CODES.md](docs/REASON_CODES.md)
- Threat model and limits: [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md)
- Architecture: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)

## Development

```sh
make help      # list all targets
make test      # manifests, generate, fmt, vet, envtest, RBAC check
make lint
```

Module path: `github.com/lastseen-operator/lastseen-operator`. This is a kubebuilder v4 project built on controller-runtime; see the [Kubebuilder Book](https://book.kubebuilder.io/introduction.html) for scaffold conventions.

## Project

- [SECURITY.md](SECURITY.md): reporting vulnerabilities
- [GOVERNANCE.md](GOVERNANCE.md): how decisions are made
- [CONTRIBUTING.md](CONTRIBUTING.md): how to contribute (commits use Conventional Commits and DCO sign-off, `git commit -s`)
- [LICENSE](LICENSE): Apache-2.0

Copyright 2026 The Lastseen Authors. Licensed under the Apache License, Version 2.0.
