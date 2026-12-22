# Architecture

lastseen-operator is an advisory Kubernetes operator. For one credential rotation it collects evidence, and it reports whether revoking the old credential looks safe. It does not rotate secrets, restart workloads or revoke anything. In versions 0.x it is **read-only on workloads and Secrets**.

## Components

| Component | Package | Responsibility |
|---|---|---|
| Custom Resource APIs (`CredentialRotation`, `ProviderConfig`) | `api/v1alpha1` | Immutable spec fields, CEL validation rules, and status subresource schema |
| Workload discovery & rollout inspection | `internal/discovery` | Namespace-scoped pod-template scanning, `KeyMapping` classification, owner-chain Pod attribution, and fail-closed rollout checks |
| Read-only PostgreSQL evidence adapter | `internal/provider/postgres` | TLS-enforced, `pg_read_all_stats`-gated `pg_stat_activity` session sampling and in-memory Pod IP attribution |
| Pure verdict & reason-code engine | `internal/verdict` | Deterministic `Blocked` / `SafeToRevoke` evaluation, ordinal confidence tiers (`High`/`Medium`/`Low`), and SHA-256 verdict hashing |
| Defense-in-depth secret redaction | `internal/redact` | Wraps loggers, errors, and status text to strip registered credentials and common encodings |
| Reconciler & durable observation state | `internal/controller` | Thin reconciliation loop (`Staged` -> `Distributed` -> `Rolled` -> `Observing`), `SIGKILL`-durable gap tracking, and status patching |
| Operator notifications | `internal/notify` | Dial-time SSRF-hardened webhook/Slack dispatcher deduplicated by `verdictHash` |
| Read-only `kubectl` plugin | `internal/cli`, `cmd/kubectl-lastseen` | Zero-telemetry `scan` and `report` commands with deterministic exit codes (`0`/`1`/`2`) |

## Data flow

1. A person creates a `ProviderConfig` (once per provider connection) and a `CredentialRotation` (once per rotation).
2. The reconciler reads the `CredentialRotation` and its `ProviderConfig`, and checks that the namespace is allowed.
3. It reads workload specs in the same namespace to find consumers that reference the Secret. It reads specs only, never Secret values.
4. It asks the provider whether the old credential was used (`EvidenceProvider.Observe`).
5. It evaluates the evidence and the consumers into a verdict (`Blocked` or `SafeToRevoke`, with a confidence and reasons).
6. It writes the result to the `status` subresource and emits Events. All text comes from fixed templates and passes through `internal/redact`.

## Lifecycle

```mermaid
stateDiagram-v2
    [*] --> Staged
    Staged --> Distributed: new key observed in a workload spec, or spec.distributedAt set
    Distributed --> Rolled: every discovered consumer started after distribution
    Rolled --> Observing: the observation window starts at status.rolledAt
    Observing --> Revocable: unreachable in 0.x
    Revocable --> Revoked: unreachable in 0.x
    Staged --> RolledBack: a consumer references the old key again
    Distributed --> RolledBack
    Rolled --> RolledBack
    Observing --> RolledBack
    Staged --> Failed: cannot evaluate
    Distributed --> Failed
    Rolled --> Failed
    Observing --> Failed
```

`Revocable` and `Revoked` exist in the API but nothing can reach them until an ADR approves a revocation milestone (docs/adr/001). `RolledBack` and `Failed` are terminal: fix the cause and create a new `CredentialRotation` (docs/adr/002).

## Attributing connections to pods by IP address: limits

If a provider reports which IP address used a credential, mapping that address to a pod is unreliable:

- **NAT and SNAT:** the provider sees the node or gateway address, not the pod's.
- **Service meshes and proxies:** the connection comes from a sidecar or egress gateway shared by many pods.
- **`hostNetwork` pods:** they share the node's address with everything else on it.
- **IP reuse:** a pod IP is reused after a pod ends, so an address seen yesterday may belong to a different pod now.

For these reasons the operator does not treat an IP match as proof of who used a credential. Evidence is tied to the credential's identity at the provider, not to pod addresses. Where an address is all a provider offers, it can only lower confidence.

## Read-only on workloads

The controller's `ClusterRole` can read the resources it observes, update the status of its own resources and create Events. It has no write verbs on Secrets, Pods, Deployments or any provider resource. The only Secret it reads is its own audit credential, in its own namespace (docs/adr/001 and 003). `hack/check-rbac.sh` enforces part of this in CI.

## API tour

A provider connection. The Secret named here lives in the operator's own namespace and holds a **read-only** audit credential. No secret value ever appears in these objects.

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: ProviderConfig
metadata:
  name: postgres-main
spec:
  type: postgresql
  postgresql:
    host: db.example.internal
    port: 5432
    database: app
    sslMode: verify-full
  adminSecretRef:
    name: lastseen-audit-credential
    usernameKey: username
    passwordKey: password
  allowedNamespaces:
    - payments
```

One rotation. One object is one rotation; start a new object for the next one.

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: payments-db-rotation-2026-12
  namespace: payments
spec:
  targetSecretRef:
    name: payments-db-credentials
  keyMapping:
    oldKeyField: password-old
    newKeyField: password-new
  providerRef:
    name: postgres-main
  target:
    identity: payments_app
  revocationPolicy:
    minObservationWindow: 10m
    scheduleSlackPercent: 150
```

The API server refuses a rotation whose old and new key names are the same:

```yaml lastseen-example-rejected
# expect: must differ
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: bad-key-names
  namespace: payments
spec:
  targetSecretRef:
    name: payments-db-credentials
  keyMapping:
    oldKeyField: password
    newKeyField: password
  providerRef:
    name: postgres-main
  target:
    identity: payments_app
```

What the operator writes back after some time. `Blocked` with `Medium` confidence means the evidence is not strong enough yet, and the reason code says why:

```yaml lastseen-status-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: payments-db-rotation-2026-12
  namespace: payments
spec:
  targetSecretRef:
    name: payments-db-credentials
  keyMapping:
    oldKeyField: password-old
    newKeyField: password-new
  providerRef:
    name: postgres-main
  target:
    identity: payments_app
status:
  observedGeneration: 1
  phase: Observing
  startedAt: "2026-12-04T09:00:00Z"
  distributedAt: "2026-12-04T09:05:00Z"
  rolledAt: "2026-12-04T09:20:00Z"
  conditions:
    - type: Distributed
      status: "True"
      reason: ObservedKeyReference
      message: A workload spec references the new key.
      lastTransitionTime: "2026-12-04T09:05:00Z"
  consumerCount: 1
  discoveredConsumers:
    - kind: Deployment
      name: payments-api
      edge: observed
      rolledToNewCredential: true
      referenceKinds:
        - env
  gateVerdict:
    decision: Blocked
    confidence: Medium
    reasons:
      - code: ObservationWindowNotElapsed
        message: The old credential has not been unused for the full observation window yet.
    evaluatedAt: "2026-12-04T09:25:00Z"
```

## Error handling

Provider errors carry one of seven kinds (docs/adr/004). The reconciler retries `ErrTransient` and `ErrRateLimited` with backoff, reports `ErrUnauthorized` as a condition with a long backoff, treats `ErrNotFound` and `ErrRetentionExceeded` as unknown evidence (never as "not used"), and reports `ErrUnsupported` and `ErrInvalidRequest` as permanent conditions until the object changes.

## Discovery (workload scanner)

`internal/discovery` finds workloads that reference one Secret, by reading their pod templates. It is pure inspection.

- It lists Deployments, StatefulSets, DaemonSets, CronJobs and Jobs in **one namespace**, page by page. It never reads a Secret, never calls Get, and never lists across namespaces. A test wraps the reader and fails if any of this happens.
- It reads these places in a template: environment variables and `envFrom` (containers and init containers), Secret volumes and projected volumes (with their `items` filters), CSI `nodePublishSecretRef`, and `imagePullSecrets`. It honours `optional` and flags `subPath` mounts.
- Every consumer it returns has edge `inferred`: the link comes from a template, not from a running pod.
- A Job started by a CronJob is folded into that CronJob only if the CronJob also references the Secret and the Job uses it the same way. Otherwise the Job is kept, because it may still use an older key.
- It returns at most 500 matching consumers and marks the result truncated beyond that. The API shows at most 50 (see docs/adr/002).
- On any error it returns no result. The controller must treat that as Blocked.

The controller wires `Scanner` and `AttributePods` directly to `mgr.GetAPIReader()` (uncached API reads) so pagination `continue` tokens work deterministically and no cluster-wide Secret cache is ever created.

**This scanner cannot see consumers that read Secrets through the Kubernetes API, or any consumer outside the cluster.** The full list of what it cannot see is in docs/THREAT_MODEL.md. Kubernetes discovery alone can never give high confidence (docs/adr/006).
