# Architecture

This page explains how Lastseen is put together and why. For the full design,
read the [architecture document](../ARCHITECTURE.md) and the
[decision records](../adr/README.md).

## The shape of the system

```text
 CredentialRotation (you create)        ProviderConfig (cluster admin creates)
          |                                        |
          v                                        v
 +-------------------------------------------------------------+
 |  Reconciler (thin: fetch, call pure functions, write status) |
 +--------------+------------------------+----------------------+
                |                        |
                v                        v
     internal/discovery          provider adapter (read-only)
     who references the Secret   who used the old credential
     (pod templates only)        (for example PostgreSQL sessions)
                |                        |
                +-----------+------------+
                            v
                  verdict: Blocked or SafeToRevoke
                  written to .status.gateVerdict
```

## Components

**Discovery** inspects pod templates in one namespace and reports the workloads
that reference the target Secret: Deployments, StatefulSets, DaemonSets, Jobs,
CronJobs and bare Pods. It never reads Secret contents. If a scan cannot finish,
the result is `Blocked`; a partial list is never presented as complete.

**Provider adapters** read usage evidence from the system that issued the
credential. The first adapter reads PostgreSQL with a read-only role, over an
encrypted connection. Adapters are replaceable; see
[Writing a provider](../WRITING_A_PROVIDER.md) and
[ADR-004](../adr/004-provider-adapter-interface.md).

**The verdict** combines both inputs. Evidence that is missing or unavailable
leads to `Blocked`, never to `SafeToRevoke`. The
[verdict model](verdict-model.md) page explains the fields.

**The CLI**, `kubectl-lastseen`, is a separate read-only binary. It sends no
telemetry and opens no database connections. See the [CLI reference](../reference/cli.md).

## Design rules that shape everything

| Rule | Why | Where it is decided |
|---|---|---|
| Advisory only in v0.x | Revoking the wrong credential causes an outage. Advice is useful before automation is trusted. | [ADR-001](../adr/001-advisory-first-and-approval-model.md) |
| The operator never reads application Secrets | The blast radius of a compromised operator stays small. The only Secret it reads is the provider audit credential, in its own namespace. | [ADR-001](../adr/001-advisory-first-and-approval-model.md), [ADR-003](../adr/003-admin-credential-and-validation-limits.md) |
| Zero secrets in the API | No secret value appears in spec, status, logs, Events, errors or docs. Only names and non-secret key identifiers. | [ADR-005](../adr/005-zero-secret-rule-and-enforcement.md) |
| Fail closed | Missing or unavailable evidence is a reason to block, not to guess. If a scan fails, the verdict is `Blocked`. | [AGENTS.md](../../AGENTS.md), [ADR-006](../adr/006-confidence-tiers-for-gate-verdicts.md) |
| Messages come from fixed templates | Status text is never copied from provider output, so a hostile provider cannot inject content. | Field descriptions in the [CredentialRotation reference](../reference/credentialrotation.md) |

## Resources

Lastseen defines two resources in the group `security.lastseen-operator.github.io`:

- [`CredentialRotation`](../reference/credentialrotation.md) is namespaced. One object describes one rotation of one credential and carries the verdict in its status.
- [`ProviderConfig`](../reference/providerconfig.md) is cluster-scoped. It says how to reach one provider and which namespaces may use it.
