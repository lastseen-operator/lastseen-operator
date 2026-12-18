# Seed Issues (`good first issue` / `help wanted`)

These 12 well-scoped issues are ready to be created on GitHub with `./scripts/seed-issues.sh` (supports `--dry-run`). Every issue respects the zero-secret rule, `v1alpha1` API stability, and the v0.x advisory-only invariant.

## Issue 1: cli: respect NO_COLOR and add --no-color flag

- **Labels:** `good first issue`, `help wanted`, `area/cli`, `size/S`
- **Estimated size:** S

### Context
Operators frequently pipe `kubectl-lastseen scan` and `kubectl-lastseen report` output into CI logs or incident tickets. Supporting the standard `NO_COLOR` environment variable and an explicit `--no-color` flag keeps text output clean in any terminal.

### Acceptance criteria
- `kubectl-lastseen scan` and `kubectl-lastseen report` accept `--no-color` (default `false`).
- Setting `NO_COLOR` (non-empty) disables ANSI styling when output is `text` or `table`.
- Existing golden tests continue to pass unchanged, and a unit test verifies `--no-color` and `NO_COLOR`.
- `docs/reference/cli.md` documents the flag.

### Pointers to files
- `cmd/kubectl-lastseen/main.go`
- `internal/cli/`
- `docs/reference/cli.md`

## Issue 2: cli: add shell completion subcommand (bash, zsh, fish)

- **Labels:** `good first issue`, `help wanted`, `area/cli`, `size/S`
- **Estimated size:** S

### Context
Users running `kubectl-lastseen` (or `kubectl lastseen`) interactively benefit from tab completion for subcommands (`scan`, `report`, `version`) and flags (`--namespace`, `--secret`, `--output`, `--check-keys`, `--timeout`).

### Acceptance criteria
- Add `kubectl-lastseen completion <bash|zsh|fish>` writing a valid completion script to stdout.
- Invalid shell arguments exit with code `1` and a clear usage message on stderr.
- Unit tests verify non-empty output for each shell and exit code `1` for an unknown shell.
- `docs/reference/cli.md` documents the `completion` subcommand.

### Pointers to files
- `cmd/kubectl-lastseen/main.go`
- `internal/cli/`
- `docs/reference/cli.md`

## Issue 3: discovery: inspect ephemeralContainers for Secret references

- **Labels:** `good first issue`, `help wanted`, `area/discovery`, `size/S`
- **Estimated size:** S

### Context
`internal/discovery` currently inspects standard pod template containers and initContainers. Debug sessions using Kubernetes `ephemeralContainers` can also reference Secrets via `env` or `envFrom`.

### Acceptance criteria
- `internal/discovery` checks `ephemeralContainers` on Pods when scanning for Secret references.
- Never reads Secret objects or calls `Get`; the existing recording-reader test continues to pass.
- Single-fault unit test verifies that a Pod referencing the target Secret only in `ephemeralContainers` is reported as a consumer.
- `docs/THREAT_MODEL.md` is updated if any blind-spot note changes.

### Pointers to files
- `internal/discovery/`
- `docs/THREAT_MODEL.md`

## Issue 4: docs: validate kubectl-lastseen JSON output examples against scan schema

- **Labels:** `good first issue`, `help wanted`, `area/docs`, `size/S`
- **Estimated size:** S

### Context
`kubectl-lastseen scan -o json` emits a versioned JSON document conforming to `schemas/lastseen.scan.v1.schema.json`. Adding a documented JSON example in `docs/reference/cli.md` and verifying it against the schema in unit tests prevents doc drift.

### Acceptance criteria
- Add a concise `scan -o json` example (with zero secret values) to `docs/reference/cli.md`.
- Add a test confirming the example validates against `schemas/lastseen.scan.v1.schema.json`.
- `make test` and `make docs-build` pass cleanly.

### Pointers to files
- `docs/reference/cli.md`
- `schemas/lastseen.scan.v1.schema.json`
- `internal/cli/`

## Issue 5: helm: expose shadow-mode and notification webhook flags in values.yaml

- **Labels:** `help wanted`, `area/helm`, `size/M`
- **Estimated size:** M

### Context
`charts/lastseen/README.md` notes that notification webhook flags are not yet exposed as Helm chart values. Exposing them cleanly lets GitOps users configure Slack/webhook notifications without patching the Deployment.

### Acceptance criteria
- Add well-documented fields in `charts/lastseen/values.yaml` for `--shadow-mode` (default `true`) and notification webhook flags (referencing Secret names/keys only, never inline secret values).
- Wire them into the manager Deployment template in `charts/lastseen/templates/`.
- Update `charts/lastseen/README.md` and `docs/how-to/gitops-and-notifications.md`.
- `make verify-release` passes with zero Helm lint errors and RBAC unchanged (`hack/check-rbac.sh`).

### Pointers to files
- `charts/lastseen/values.yaml`
- `charts/lastseen/templates/`
- `charts/lastseen/README.md`
- `docs/how-to/gitops-and-notifications.md`

## Issue 6: helm: add optional Prometheus ServiceMonitor template

- **Labels:** `good first issue`, `help wanted`, `area/helm`, `size/M`
- **Estimated size:** M

### Context
The operator exposes HTTPS metrics on port 8443, and `charts/lastseen/README.md` documents the `*-metrics-reader` ClusterRole. Adding an opt-in `ServiceMonitor` template (`metrics.serviceMonitor.enabled: false` by default) streamlines Prometheus Operator setups.

### Acceptance criteria
- Add `charts/lastseen/templates/servicemonitor.yaml` gated by `metrics.serviceMonitor.enabled` (default `false`).
- Support custom labels, scrape interval, and TLS config in `values.yaml`.
- Verify `helm template` renders cleanly both enabled and disabled, and `make verify-release` passes.
- Document usage in `charts/lastseen/README.md`.

### Pointers to files
- `charts/lastseen/values.yaml`
- `charts/lastseen/templates/`
- `charts/lastseen/README.md`

## Issue 7: provider/postgres: add unit tests for TLS mode and timeout error classification

- **Labels:** `good first issue`, `help wanted`, `area/provider`, `size/M`
- **Estimated size:** M

### Context
The PostgreSQL adapter enforces TLS and read-only preflight checks and must map provider errors to fixed-template reason codes without leaking raw database error strings or credentials into status or logs.

### Acceptance criteria
- Add single-fault unit tests covering `pg_read_all_stats` missing, TLS handshake failure, and `statement_timeout` expiration.
- Assert exact error types, fixed-template messages, and that no connection password or raw SQL/server banner appears in the returned error or status reason.
- `GOFLAGS=-p=1 make test` and `GOFLAGS=-p=1 make lint` pass.

### Pointers to files
- `internal/provider/postgres/`
- `docs/REASON_CODES.md`
- `docs/adr/005-zero-secret-rule-and-enforcement.md`

## Issue 8: bench: add JSON diff helper comparing two benchmark result files

- **Labels:** `help wanted`, `area/bench`, `size/M`
- **Estimated size:** M

### Context
`make bench` writes `docs/benchmarks/results.json`. Comparing two runs (e.g., before and after a verdict-engine or sampling change) currently requires manual inspection of JSON.

### Acceptance criteria
- Add a `--diff <baseline.json> <candidate.json>` flag (or subcommand) to `bench/cmd/lastseen-bench` that prints a concise table of per-family deltas (false-safe rate, false-block rate, latency).
- Exit non-zero if a candidate introduces a regression in false-safe rate outside documented weaknesses.
- Add unit tests with fixture JSON files and document usage in `docs/benchmarks/README.md`.

### Pointers to files
- `bench/cmd/lastseen-bench/`
- `docs/BENCHMARK_SPEC.md`
- `docs/benchmarks/README.md`

## Issue 9: demo: add a live PostgreSQL variant of the 3am-cronjob demo

- **Labels:** `help wanted`, `area/docs`, `size/M`
- **Estimated size:** M

### Context
`demo/3am-cronjob/run.sh` demonstrates Kubernetes consumer discovery with `kubectl-lastseen`. Adding an optional `--with-postgres` mode (or sibling script) using a throwaway TLS `postgres:17-alpine` container lets evaluators see live `pg_stat_activity` evidence transition a `CredentialRotation` from `Blocked` to `SafeToRevoke`.

### Acceptance criteria
- Uses runtime-generated ephemeral passwords (never committed, never printed).
- Configures a dedicated `lastseen_audit` role with `pg_read_all_stats` only, matching `docs/how-to/postgresql-audit-role.md`.
- Cleans up all resources on exit (trap EXIT) and stays within 4 GB RAM.
- Documented in `docs/how-to/postgresql-audit-role.md`.

### Pointers to files
- `demo/3am-cronjob/run.sh`
- `Makefile` (`test-integration-pg` target for TLS Postgres setup reference)
- `docs/how-to/postgresql-audit-role.md`

## Issue 10: docs: add Prometheus alert rules and Grafana dashboard for Blocked rotations

- **Labels:** `good first issue`, `help wanted`, `area/docs`, `size/M`
- **Estimated size:** M

### Context
Operators running Lastseen in shadow mode need ready-to-use alert rules (for example, a rotation stuck in `Blocked` or a `ProviderConfig` reporting `Ready=False`) and a minimal Grafana dashboard.

### Acceptance criteria
- Document example PrometheusRule alerts (tagged `lastseen-not-a-resource` in any Markdown YAML fence) using only metrics actually emitted by the operator.
- Include a minimal, version-controlled dashboard JSON or guide under `docs/` referenced from `docs/RUNBOOK.md`.
- `make test` (`docs/docs_test.go`) and `make docs-build` pass.

### Pointers to files
- `docs/RUNBOOK.md`
- `docs/how-to/gitops-and-notifications.md`
- `docs/docs_test.go`

## Issue 11: provider: implement read-only AWS IAM adapter (GetAccessKeyLastUsed)

- **Labels:** `help wanted`, `area/provider`, `size/L`
- **Estimated size:** L

### Context
`ProviderConfig` already defines `type: aws-iam` with `spec.awsIam.region` in `v1alpha1`. Implementing the read-only adapter using IAM `GetAccessKeyLastUsed` (and documenting its latency/granularity blind spots) is a core v0.4 milestone item.

### Acceptance criteria
- Implement the `Provider` interface from `docs/adr/004-provider-adapter-interface.md` under `internal/provider/awsiam/`.
- Read-only only: never call `DeleteAccessKey` or `UpdateAccessKey` (R10 advisory-only invariant).
- Zero secret values in logs, errors, or status (R4).
- Fail closed on missing IAM permissions (`iam:GetAccessKeyLastUsed`) or throttled responses.
- Unit tests with mocked AWS SDK client + blind spots documented in `docs/THREAT_MODEL.md`.

### Pointers to files
- `docs/WRITING_A_PROVIDER.md`
- `docs/adr/004-provider-adapter-interface.md`
- `docs/reference/providerconfig.md`
- `internal/provider/`

## Issue 12: provider: design proposal (ADR) for read-only MySQL / MariaDB adapter

- **Labels:** `help wanted`, `area/provider`, `size/L`
- **Estimated size:** L

### Context
Before adding a new provider type to `ProviderConfig` (which requires a CRD schema change), `v1alpha1` stability (R3) requires an accepted Architecture Decision Record detailing the read-only audit role, TLS posture, sampling source (`performance_schema` / `information_schema.processlist`), and blind spots.

### Acceptance criteria
- Open a GitHub Discussion under **Provider Adapters** to gather feedback, then submit a numbered ADR under `docs/adr/`.
- Specify minimum read-only grants, fail-closed preflight query, TLS enforcement, and short-lived connection blind spots.
- Do not modify `api/v1alpha1/*_types.go` until the ADR is accepted.

### Pointers to files
- `docs/WRITING_A_PROVIDER.md`
- `docs/adr/README.md`
- `docs/adr/003-admin-credential-and-validation-limits.md`
- `docs/adr/004-provider-adapter-interface.md`
