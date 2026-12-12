# Argo CD

| Item | Status |
| --- | --- |
| Server-side apply under the field manager `argocd-application-controller` keeps `.spec` and `metadata.generation` unchanged, and the manager owns only status | [VERIFIED IN KIND] with `kubectl apply --server-side --field-manager=argocd-application-controller`, not the real Argo CD |
| The custom Lua health check inside a running Argo CD | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |
| An Argo CD `Application` with server-side apply sync | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |

## The contract

Lastseen writes only to the `/status` subresource of `CredentialRotation` and
`ProviderConfig`. It never changes `.spec` or `.metadata`. Argo CD owns the spec,
the operator owns the status, and the two never touch the same field. A sync
therefore finds no drift to repair. The full contract and the health check are in
[../GITOPS.md](../GITOPS.md); this page does not repeat them.

[VERIFIED IN KIND] `scripts/test-integrations.sh` applies the rotation with
`--server-side --field-manager=argocd-application-controller`, simulates a rollout,
re-applies the same manifest as a resync, waits for two more evaluations and then
checks:

- `metadata.generation` is the same as before;
- `status.observedGeneration` equals `metadata.generation`;
- `.spec` is byte-for-byte the same;
- no field manager other than `argocd-application-controller` owns a `.spec` field or
  a metadata field (annotations, labels, finalizers, owner references).

## Application settings

[NOT TESTED IN CI - EXTERNAL CONTROLLER] Ask Argo CD to apply server-side, so the
field ownership is recorded:

```yaml lastseen-not-a-resource
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: payments-rotations
  namespace: argocd
spec:
  project: default
  source:
    repoURL: https://git.example.internal/platform/payments-config.git
    path: rotations
    targetRevision: main
  destination:
    server: https://kubernetes.default.svc
    namespace: payments
  syncPolicy:
    syncOptions:
      - ServerSideApply=true
```

## Health check

[NOT TESTED IN CI - EXTERNAL CONTROLLER] Add the Lua health check from
[../GITOPS.md](../GITOPS.md) to `argocd-cm`. It maps the `kstatus` conditions like this:

| Rotation state | Argo CD health |
| --- | --- |
| No status yet, or `observedGeneration` behind `generation` | Progressing |
| `Stalled=True` (evidence unavailable, or an ExternalSecret owns the Secret) | Degraded |
| `Ready=False` | Degraded |
| `Reconciling=True` (awaiting rollout, or observing) | Progressing |
| `Ready=True` | Healthy, with the decision in the message |

`Healthy` means Lastseen could evaluate the rotation. It is **not** permission to
revoke anything. Read `status.gateVerdict` before you act.

## Cautions

- **Do not re-create the object to "refresh" it.** The observation state, including
  sightings of the old credential, lives in `.status`. If Argo CD prunes and
  re-creates the `CredentialRotation`, the observation starts again. Avoid `Replace=true`
  and `Prune` on rotations that are in progress.
- **Do not put `.status` in Git.** The manifest should contain `spec` only.
- **One object per rotation.** Name each rotation for its date or version, and retire
  the object when the rotation is finished.
