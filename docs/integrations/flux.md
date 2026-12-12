# Flux

| Item | Status |
| --- | --- |
| The `kstatus` conditions `Ready`, `Reconciling` and `Stalled` that Flux reads, shown for an ExternalSecret stall and for observation | [VERIFIED IN KIND] as condition values read from the rotation's status |
| Flux `kustomize-controller` applying the rotation and acting on health | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |
| The `healthCheckExprs` CEL expressions | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |

## The contract

Lastseen reports `kstatus` conditions on `CredentialRotation` and writes nothing but
status, so an apply by Flux produces no spec drift. The condition table, the
`healthCheckExprs` example and the advisory boundary are in [../GITOPS.md](../GITOPS.md).
This page does not copy them, so that there is one version to keep correct.

[VERIFIED IN KIND] `scripts/test-integrations.sh` reads these values from a live
rotation:

| Situation in the test | `Stalled` | `Reconciling` |
| --- | --- | --- |
| An ExternalSecret targets the Secret | `True`, reason `ExternallyManaged` | `False`, reason `Evaluated` |
| The ExternalSecret was removed and the window is running | `False`, reason `NotStalled` | `True`, reason `Observing` |

The test does not install Flux and does not run the CEL expressions.

## Using it with Flux

[NOT TESTED IN CI - EXTERNAL CONTROLLER] `kustomize-controller` understands
`kstatus`, so `wait: true` on the `Kustomization` that holds your rotations is
enough for Flux to wait for `Reconciling` to clear. Flux applies with server-side
apply, so status and spec stay separate. Check the field manager name and the
`healthCheckExprs` requirements (Flux v2.4 or later, as noted in GITOPS.md) against the
Flux documentation for your version.

```yaml lastseen-not-a-resource
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: payments-rotations
  namespace: flux-system
spec:
  interval: 10m
  path: ./clusters/prod/rotations
  prune: false
  sourceRef:
    kind: GitRepository
    name: platform-config
  wait: true
  timeout: 5m
```

A rotation that is `Observing` for a long window is `Reconciling=True`, so a
`wait: true` Kustomization can stay in progress until the window ends and may time
out. Put rotations in their own `Kustomization`, keep `wait` off for them, or use the
`healthCheckExprs` from GITOPS.md so that observation is treated as progress.

## Cautions

- `prune: false` is shown on purpose. If Flux prunes a rotation, the observation state
  in `.status` goes with it, and a re-created object starts the window again.
- `Ready=True` or `current` means Lastseen evaluated the rotation. It is not
  permission to revoke. Read `status.gateVerdict`.
