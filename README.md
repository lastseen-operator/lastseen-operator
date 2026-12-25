# lastseen-operator

[![CI](https://github.com/lastseen-operator/lastseen-operator/actions/workflows/ci.yml/badge.svg)](https://github.com/lastseen-operator/lastseen-operator/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/lastseen-operator/lastseen-operator/badge)](https://scorecard.dev/viewer/?uri=github.com/lastseen-operator/lastseen-operator)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26.12-00ADD8.svg)](go.mod)

**Lastseen** is an evidence-gated, advisory-only Kubernetes operator and read-only `kubectl` plugin (`kubectl-lastseen`) that prevents the 3 AM CronJob credential-rotation outage: when an application Deployment rolls cleanly to a new Secret and dashboards stay green, revoking the old database credential silently breaks forgotten batch jobs or leftover workloads hours later. Lastseen combines read-only Kubernetes pod-template discovery across six workload kinds with read-only provider usage evidence (such as PostgreSQL `pg_stat_activity` sampling) to emit a fail-closed `Blocked` or `SafeToRevoke` advisory verdict on a `CredentialRotation` object before anything is retired. In v0.x, Lastseen never revokes, deletes, or alters a provider credential, and never mutates your workloads or Secrets.

## Quickstart & Terminal Demo

[![Watch 60s Terminal Demo](https://img.shields.io/badge/Terminal_Demo-Watch_on_Asciinema_(60s)-EA5455?style=for-the-badge&logo=asciinema&logoColor=white)](https://asciinema.org/a/f3kAQsd51kzGtBGN)


Run the 10-minute Kind quickstart (continuously tested in CI via `make quickstart-test`): see [docs/quickstart.md](docs/quickstart.md).

Or try the local 60-second CLI demo:

```sh
make build-cli
make demo          # creates a throwaway kind cluster, runs the scan before and after CronJob migration
make demo-clean    # deletes the kind cluster
```

### Record a real terminal session (Asciinema)

To capture a real terminal recording of the demo into `docs/assets/quickstart.cast` (using `asciinema rec` if installed, or a built-in Python PTY asciicast v2 recorder):

```sh
./scripts/record-demo.sh                      # records demo/3am-cronjob/run.sh -> docs/assets/quickstart.cast
./scripts/record-demo.sh --mode quickstart    # records scripts/test-quickstart.sh -> docs/assets/quickstart.cast
```

Once recorded, replay locally with `asciinema play docs/assets/quickstart.cast`.

### Read-only CLI (`kubectl-lastseen`)

Put `bin/kubectl-lastseen` on your `PATH` to invoke it as `kubectl lastseen`:

```sh
kubectl-lastseen scan -n <namespace> --secret <old-secret-name> --check-keys
kubectl-lastseen report -n <namespace>
```

- Exit `0`: scan complete with no known consumers (`scan`), or every `CredentialRotation` has no known blockers (`report`).
- Exit `1`: invalid flags or runtime error.
- Exit `2`: consumers/blockers found, incomplete scan, or namespace has no `CredentialRotation`.

Full CLI flags and exit codes: [docs/reference/cli.md](docs/reference/cli.md).

## How Lastseen Compares

Lastseen does not replace secret managers or rotation engines; it sits in front of the **revocation** step to answer whether anything still depends on the old credential.

| Tool | Primary job | Tracks K8s Secret consumers? | Reads provider usage evidence? | Revokes or mutates credentials? |
| --- | --- | --- | --- | --- |
| **Kubernetes native Secrets** | Store key-value pairs in etcd | No | No | No |
| **External Secrets Operator (ESO)** | Sync secrets from external stores into K8s Secrets | No | No | No (syncs/updates Secrets) |
| **Stakater Reloader** | Restart Deployments/StatefulSets/DaemonSets when Secrets change | Watches mounted refs for restarts only (not CronJobs/Jobs) | No | No (mutates workload rollouts) |
| **HashiCorp Vault dynamic secrets** | Mint short-lived, lease-bound credentials per client | No (relies on lease TTLs) | Lease tracking only | Yes (revokes on lease expiry) |
| **Lastseen (v0.x)** | Evidence-gated revocation advice before retiring an old credential | Yes (6 workload kinds, pod templates only) | Yes (read-only provider adapters) | **No** (advisory-only in v0.x) |

See [docs/COMPARISON.md](docs/COMPARISON.md) for the full analysis and [docs/integrations/README.md](docs/integrations/README.md) for guides on pairing Lastseen with Argo CD, Flux, ESO, Reloader, and Vault.

## Honest Limitations

A `SafeToRevoke` verdict (even at `High` confidence) means **no use was observed** across discovered Kubernetes workloads and sampled primary sessions—**not** a proof that revoking the credential will cause no outage, and never autonomous revocation permission. By design, Lastseen fails closed (`Blocked`) whenever evidence is missing, degraded, or incomplete, but it cannot observe:

- **Unconfigured read replicas:** `pg_stat_activity` queries the configured primary plus any endpoints listed in `spec.postgresql.readReplicas`. Any unconfigured read replica is outside the audit view.
- **Short-lived connections (< 15s):** Periodic `pg_stat_activity` sampling (default 15s interval) can miss a bursty client that connects, queries, and disconnects between ticks.
- **External & quiet clients outside the window:** Laptops, scripts, CI runners, or unscheduled jobs running less often than `minObservationWindow` are only visible if they hold a session during a sample tick.
- **Shared connection poolers (PgBouncer / RDS Proxy):** When workloads connect through a connection pooler, `pg_stat_activity` observes the pooler's address rather than individual Pod IPs. Configuring `spec.postgresql.trustedPoolerCIDRs` classifies pooler traffic explicitly (`LS-POOLED-SESSION-ACTIVE`) with pooler drain/reload guidance, though per-Pod attribution behind multiplexed poolers still requires per-service database roles.
- **Runtime Kubernetes Secret API reads:** Workloads that fetch Secrets dynamically via the Kubernetes API without a pod-template reference (`env`, `envFrom`, `volume`, `projected`, `csi`, `imagePullSecret`) are not discovered.
- **Copies in external systems:** Credentials copied into external vaults, CI pipelines, or config files are outside cluster visibility.
- **Single-vantage-point advisory scope:** Verdicts reflect one cluster and one configured provider audit view, and in v0.x no action is taken automatically.

Read the full threat model and blind-spot analysis in [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) and falsification results in [docs/benchmarks/RESULTS.md](docs/benchmarks/RESULTS.md).

## Roadmap

See [ROADMAP.md](ROADMAP.md) for milestone targets (v0.1 through v1beta1) and explicit non-goals.

## Documentation & Community

- **Quickstart:** [docs/quickstart.md](docs/quickstart.md)
- **Architecture & ADRs:** [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/adr/README.md](docs/adr/README.md)
- **Threat model:** [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md)
- **Reason codes & runbook:** [docs/REASON_CODES.md](docs/REASON_CODES.md), [docs/RUNBOOK.md](docs/RUNBOOK.md)
- **Contributing:** [CONTRIBUTING.md](CONTRIBUTING.md) (Conventional Commits + DCO `git commit -s`)
- **Security policy:** [SECURITY.md](SECURITY.md)

## Development

```sh
make help                           # list all targets
GOFLAGS=-p=1 make test              # manifests, generate, fmt, vet, envtest, RBAC guard
GOFLAGS=-p=1 make bench-smoke       # fast 20-trial falsification gate
make docs-build                     # CRD reference drift check + mkdocs build --strict
make quickstart-test                # end-to-end Kind cluster quickstart check
```

On memory-constrained machines (e.g., 4 GB RAM VMs), cap Go compiler parallelism:

```sh
export GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOGC=40
```

Copyright 2026 The Lastseen Authors. Licensed under the [Apache License, Version 2.0](LICENSE).
