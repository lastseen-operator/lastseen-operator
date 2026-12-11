# GitOps Integration (Argo CD & Flux)

Lastseen is **advisory only** and follows a strict **status-only GitOps contract**:

- The operator only writes to the `/status` subresource of `CredentialRotation` and `ProviderConfig`.
- It never mutates `.spec` or `.metadata` (no annotations, labels, or finalizer churn on spec fields), so Server-Side Apply loops in Argo CD and Flux produce **zero spec drift**.
- GitOps health reflects whether Lastseen can evaluate the rotation — **never** permission to revoke a credential.

## `kstatus` Conditions Contract

`CredentialRotation` reports standard [`kstatus`](https://github.com/kubernetes-sigs/cli-utils/blob/master/pkg/kstatus/README.md) conditions in `.status.conditions`:

| Condition | Status | Reason | Meaning |
| --- | --- | --- | --- |
| `Ready` | `True` | `VerdictEvaluated` | The advisory verdict was evaluated (not permission to revoke). |
| `Ready` | `False` | `EvidenceUnavailable` | Required evidence is missing, unreachable, or incomplete. |
| `Reconciling` | `True` | `AwaitingRollout` | Waiting for discovered consumers to roll to the new credential. |
| `Reconciling` | `True` | `Observing` | All consumers rolled; observation window is in progress. |
| `Reconciling` | `False` | `Evaluated` | No active observation is pending (or evaluation is stalled). |
| `Stalled` | `True` | `EvidenceUnavailable` | Missing provider/discovery evidence prevents progress. |
| `Stalled` | `True` | `ExternallyManaged` | Another controller (e.g., ExternalSecret) manages the Secret. |
| `Stalled` | `False` | `NotStalled` | Evaluation can make progress. |

## Argo CD Custom Health Check

Add the following Lua health check to `argocd-cm` in the `argocd` namespace so Argo CD surfaces `Progressing`, `Degraded`, and `Healthy` accurately for `CredentialRotation` resources:

```yaml lastseen-not-a-resource
apiVersion: v1
kind: ConfigMap
metadata:
  name: argocd-cm
  namespace: argocd
data:
  resource.customizations.health.security.lastseen-operator.github.io_CredentialRotation: |
    hs = {}
    if obj.status == nil or obj.status.conditions == nil then
      hs.status = "Progressing"
      hs.message = "Waiting for Lastseen operator to evaluate CredentialRotation."
      return hs
    end

    if obj.metadata ~= nil and obj.metadata.generation ~= nil and obj.status.observedGeneration ~= nil then
      if obj.status.observedGeneration < obj.metadata.generation then
        hs.status = "Progressing"
        hs.message = "Waiting for Lastseen operator to observe latest spec generation."
        return hs
      end
    end

    local ready = nil
    local reconciling = nil
    local stalled = nil
    for _, c in ipairs(obj.status.conditions) do
      if c.type == "Ready" then
        ready = c
      elseif c.type == "Reconciling" then
        reconciling = c
      elseif c.type == "Stalled" then
        stalled = c
      end
    end

    if stalled ~= nil and stalled.status == "True" then
      hs.status = "Degraded"
      hs.message = stalled.message or "CredentialRotation evaluation is stalled."
      return hs
    end

    if ready ~= nil and ready.status == "False" then
      hs.status = "Degraded"
      hs.message = ready.message or "CredentialRotation advisory verdict could not be evaluated."
      return hs
    end

    if reconciling ~= nil and reconciling.status == "True" then
      hs.status = "Progressing"
      hs.message = reconciling.message or "CredentialRotation observation is in progress."
      return hs
    end

    if ready ~= nil and ready.status == "True" then
      local decision = "Unknown"
      if obj.status.gateVerdict ~= nil and obj.status.gateVerdict.decision ~= nil then
        decision = obj.status.gateVerdict.decision
      end
      hs.status = "Healthy"
      hs.message = "Advisory verdict evaluated (" .. decision .. "); this is not permission to revoke."
      return hs
    end

    hs.status = "Progressing"
    hs.message = "Waiting for Ready condition."
    return hs
```

## Flux (`kustomize-controller`) Guidance

Flux's `kustomize-controller` natively understands `kstatus` (`Ready`, `Reconciling`, `Stalled`), so `wait: true` works out of the box with no extra configuration.

If you want explicit CEL health evaluation (Flux v2.4+ `healthCheckExprs`), configure your `Kustomization` as follows:

```yaml lastseen-not-a-resource
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata:
  name: lastseen-rotations
  namespace: flux-system
spec:
  interval: 5m
  path: ./clusters/prod/rotations
  prune: true
  sourceRef:
    kind: GitRepository
    name: platform-config
  wait: true
  healthCheckExprs:
    - apiVersion: security.lastseen-operator.github.io/v1alpha1
      kind: CredentialRotation
      failed: >-
        status.conditions.exists(c, c.type == 'Stalled' && c.status == 'True') ||
        status.conditions.exists(c, c.type == 'Ready' && c.status == 'False')
      inProgress: >-
        !has(status.observedGeneration) ||
        status.observedGeneration < metadata.generation ||
        status.conditions.exists(c, c.type == 'Reconciling' && c.status == 'True')
      current: >-
        has(status.observedGeneration) &&
        status.observedGeneration == metadata.generation &&
        status.conditions.exists(c, c.type == 'Ready' && c.status == 'True') &&
        !status.conditions.exists(c, c.type == 'Reconciling' && c.status == 'True') &&
        !status.conditions.exists(c, c.type == 'Stalled' && c.status == 'True')
```

> **Advisory boundary:** Even when Argo CD reports `Healthy` or Flux marks a `CredentialRotation` as `current`, Lastseen has only completed an advisory evaluation. Revocation remains an explicit human or external workflow step after reviewing `.status.gateVerdict`, `.status.firstEligibleAt`, and the documented blind spots.
