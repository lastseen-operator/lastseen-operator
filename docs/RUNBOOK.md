# Runbook

For people running lastseen-operator. The operator is advisory only: it never changes credentials or workloads, so none of the steps below can break a running application unless you choose to roll one back yourself.

## Ground rules for diagnostics

- Never run `kubectl get secret ... -o yaml` or `-o json`. They print the Secret's data.
- To see which keys a Secret has, use `kubectl describe secret NAME -n NAMESPACE`. It lists key names and sizes, not values.
- Operator logs are redacted, but treat them as sensitive. Do not paste them into public places without reading them first.
- If you ever see something that looks like a credential in the operator's output, stop, rotate that credential, and report it privately (see `SECURITY.md`).

Names below assume the default install: namespace `lastseen-system`, deployment `lastseen-controller-manager`. Replace `NAMESPACE` and `NAME` with your own values.

## A rotation is stuck

Start by looking at the object.

```bash
kubectl get credentialrotations -n NAMESPACE
kubectl describe credentialrotation NAME -n NAMESPACE
```

`describe` shows conditions and recent Events. For just the phase and verdict:

```bash
kubectl get credentialrotation NAME -n NAMESPACE -o jsonpath='phase={.status.phase} verdict={.status.gateVerdict.decision} confidence={.status.gateVerdict.confidence}'
```

| What you see | What it means | What to do |
|---|---|---|
| Phase `Staged` for a long time | The operator has seen no sign that the new credential was distributed | If your workloads use `envFrom` or mount the whole Secret, the operator cannot see key names. Set `spec.distributedAt` to the time you distributed it. It can be set once. |
| Phase `Distributed`, never `Rolled` | Some consumer has not restarted since distribution | List the consumers in `status.discoveredConsumers`. Restart those workloads yourself. The operator never restarts anything. |
| Phase `Observing`, verdict `Blocked` | The window is not over, or the evidence is not strong enough | Read `status.gateVerdict.reasons`. Each has a code and a message |
| Confidence `Medium` or `Low` | The evidence is incomplete (see `docs/THREAT_MODEL.md`) | This is expected for many setups. Do not revoke on this verdict |
| Phase `Failed` | The operator cannot evaluate this rotation | Read the Events and conditions, fix the cause, and create a new CredentialRotation |
| Reason `CredentialNotRedactable` | The audit credential is too short or too repetitive to redact safely | Replace the audit credential with a longer, more varied one |

To list the reason codes without the rest:

```bash
kubectl get credentialrotation NAME -n NAMESPACE -o jsonpath='{.status.gateVerdict.reasons[*].code}'
```

## Roll back by hand

The operator cannot roll anything back. If the new credential causes trouble:

1. **Do not revoke the old credential.** It is your way back.
2. Put the workloads back on the old credential with your normal process. For a Deployment that you changed, for example:
   ```bash
   kubectl rollout undo deployment/NAME -n NAMESPACE
   kubectl rollout status deployment/NAME -n NAMESPACE
   ```
3. Leave the CredentialRotation as it is. If the operator sees consumers using the old key again, it moves the object to `RolledBack`, a terminal phase.
4. Fix the problem, then start a **new** rotation with a new CredentialRotation object.

## Check that the operator is healthy

```bash
kubectl get pods -n lastseen-system
kubectl logs -n lastseen-system deployment/lastseen-controller-manager --tail=100
kubectl get events -n NAMESPACE --field-selector involvedObject.kind=CredentialRotation
```

Useful signs in the logs: repeated rate-limit messages mean the provider is throttling you. Repeated "access denied" means the audit credential is wrong or lacks read access.

## Check what the operator is allowed to do

```bash
kubectl auth can-i delete secrets --as=system:serviceaccount:lastseen-system:lastseen-controller-manager
kubectl auth can-i update deployments --as=system:serviceaccount:lastseen-system:lastseen-controller-manager -n NAMESPACE
```

Both should answer `no`. If either answers `yes`, the installation does not match the project's design. Stop and report it.

## What to include when you ask for help

- The output of `kubectl describe credentialrotation NAME -n NAMESPACE`
- The reason codes (command above)
- The operator version and the Kubernetes version
- Never: Secret data, tokens, connection strings or unredacted logs
