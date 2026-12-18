# CLI reference

`kubectl-lastseen` is a read-only command-line client. It sends no telemetry,
makes no update checks, and opens no database connections. It only reads from
the Kubernetes API of your current context (see [ADR-009](../adr/009-cli-scope.md)).

## Install

Build it from a checkout of this repository:

```bash
make build-cli
./bin/kubectl-lastseen version
```

To use it as `kubectl lastseen`, put `bin/kubectl-lastseen` on your `PATH`.
`kubectl` discovers any executable named `kubectl-lastseen`.

## Commands

| Command | What it does |
| --- | --- |
| `scan` | Read-only scan of one namespace for consumers of a Secret. |
| `report` | Advisory shadow report for the `CredentialRotation` objects in a namespace. |
| `version` | Print the binary version. |

---

### `scan`

Inspects pod templates in a single namespace (`Deployment`, `StatefulSet`,
`DaemonSet`, `Job`, `CronJob`, and bare `Pod`) to report workloads referencing
the target Secret. It never reads Secret values.

```bash
kubectl-lastseen scan -n <namespace> --secret <secret-name> [flags]
```

#### Flags

| Flag | Type | Required | Default | Description |
| --- | --- | --- | --- | --- |
| `-n`, `--namespace` | `string` | yes | - | Namespace to scan. |
| `--secret` | `string` | yes | - | Name of the Secret whose consumers to find. |
| `--kubeconfig` | `string` | no | - | Path to kubeconfig file (uses default loading rules if unset). |
| `--context` | `string` | no | - | Kubeconfig context to use. |
| `--check-keys` | `bool` | no | `false` | Check key-level Secret references in pod templates (never reads Secret values). |
| `-o`, `--output` | `string` | no | `"text"` | Output format: `text` or `json` (JSON conforms to `schemas/lastseen.scan.v1.schema.json`). |
| `--timeout` | `duration` | no | `15s` | Maximum time to wait for Kubernetes API list requests. |

#### Exit codes (`scan`)

| Code | Meaning |
| --- | --- |
| `0` | Scan completed and no known consumers were found in the scanned namespace. |
| `1` | Invalid flags or runtime error. |
| `2` | Consumers or blockers were found, or the scan could not complete. |

---

### `report`

Prints an advisory shadow report summarizing the `CredentialRotation` objects in
a namespace. See [The verdict model](../concepts/verdict-model.md).

```bash
kubectl-lastseen report -n <namespace> [flags]
```

#### Flags

| Flag | Type | Required | Default | Description |
| --- | --- | --- | --- | --- |
| `-n`, `--namespace` | `string` | yes | - | Namespace containing `CredentialRotation` objects. |
| `--kubeconfig` | `string` | no | - | Path to kubeconfig file (uses default loading rules if unset). |
| `--context` | `string` | no | - | Kubeconfig context to use. |
| `-o`, `--output` | `string` | no | `"table"` | Output format: `table` or `json`. |
| `--timeout` | `duration` | no | `15s` | Maximum time to wait for Kubernetes API list requests. |

#### Exit codes (`report`)

| Code | Meaning |
| --- | --- |
| `0` | Every `CredentialRotation` in the namespace has no known blockers. |
| `1` | Invalid flags or runtime error. |
| `2` | At least one blocker was found, or the namespace has no `CredentialRotation` objects. |

A scan or report that cannot complete exits `2`, not `0`: missing evidence is
never reported as safe. Scripts should treat `0` as the only clean result.
