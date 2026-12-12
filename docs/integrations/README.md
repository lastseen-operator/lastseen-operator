# Integrations

Lastseen answers one question: has the old credential stopped being used, so that
a human or a pipeline can revoke it? It is advisory only ([ADR-001](../adr/001-advisory-first-and-approval-model.md)).
It never creates, changes or deletes a Secret or a workload. Its only writes are
the `.status` of its own objects, Events and its leader-election Lease.

That makes it a complement to the tools that produce, reload and deploy your
credentials. It does not replace any of them.

## Verification markers

Every integration page marks each example with one of two labels:

- **[VERIFIED IN KIND]** is exercised by `scripts/test-integrations.sh` on a
  throwaway Kind cluster. Read the page to see exactly what that means: in some
  cases only a stand-in is installed, not the vendor's controller.
- **[NOT TESTED IN CI - EXTERNAL CONTROLLER]** needs a vendor controller that the
  Kind test does not install. Treat these examples as unproven. Check them against
  the vendor's documentation for your version.

## Matrix

| Tool | Role | What Lastseen adds | Lastseen never | Page | Status |
| --- | --- | --- | --- | --- | --- |
| External Secrets Operator | Produces the Kubernetes Secret from an external store | Blocks with `LS-EXTERNALLY-MANAGED` while an ExternalSecret targets the Secret | Edits the ExternalSecret or the Secret | [external-secrets.md](external-secrets.md) | Detection [VERIFIED IN KIND] with a stand-in CRD; real ESO [NOT TESTED IN CI - EXTERNAL CONTROLLER] |
| Stakater Reloader | Restarts workloads when a Secret changes | Checks that every consumer, annotated or not, rolled and stopped using the old credential | Restarts anything, or reads Reloader annotations | [reloader.md](reloader.md) | Rollout simulation [VERIFIED IN KIND]; real Reloader [NOT TESTED IN CI - EXTERNAL CONTROLLER] |
| HashiCorp Vault and Vault Secrets Operator | Issues and rotates credentials with leases | A verdict to read before a manual or pipeline lease revocation | Talks to Vault | [vault.md](vault.md) | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |
| Argo CD | Applies manifests from Git | Status-only writes, so a sync sees no spec drift; a health check for the rotation | Changes `.spec` or `.metadata` | [argocd.md](argocd.md) | Server-side apply zero-drift [VERIFIED IN KIND]; real Argo CD [NOT TESTED IN CI - EXTERNAL CONTROLLER] |
| Flux | Applies manifests from Git | `kstatus` conditions that `wait: true` understands | Changes `.spec` or `.metadata` | [flux.md](flux.md) | Conditions [VERIFIED IN KIND]; real Flux [NOT TESTED IN CI - EXTERNAL CONTROLLER] |

## What "verified" does and does not cover

The Kind test deploys the real manager image and a real PostgreSQL. It checks:

1. With an ExternalSecret that targets the Secret, the rotation reports
   `Stalled=True` with reason `ExternallyManaged` and a `Blocked` verdict with
   reason `ExternallyManaged` (code `LS-EXTERNALLY-MANAGED`). After the
   ExternalSecret is removed, the block lifts and the rotation is `Observing`.
2. A `CredentialRotation` applied with server-side apply under the field manager
   `argocd-application-controller` keeps its `metadata.generation`, its `.spec`
   and its ownership of `.spec` after a simulated Reloader-style rollout and a
   resync. `status.observedGeneration` equals the generation.

It does not install the External Secrets Operator, Stakater Reloader, Argo CD,
Flux or Vault. The ExternalSecret CRD in the test is a minimal stand-in with no
controller behind it, and the Reloader rollout is a hand-made annotation patch.

## Run the test

You need Docker, Kind, kubectl, openssl and make. The run builds the manager
image, so allow several minutes and a network connection.

```bash
SMOKE_WAIT=180s make test-integrations-kind
```

The test uses a throwaway kubeconfig and a Kind cluster named
`lastseen-integrations`. It deletes the cluster and restores
`config/manager/kustomization.yaml` on exit. `SMOKE_WAIT` is the timeout for each
wait, in whole seconds with an `s` suffix. The default is `90s`.

## Limits that apply to every integration

- A verdict is evidence, not proof. See [THREAT_MODEL.md](../THREAT_MODEL.md) and
  the blind spots in [REASON_CODES.md](../REASON_CODES.md).
- The benchmark results in [../benchmarks/RESULTS.md](../benchmarks/RESULTS.md)
  describe a scripted scenario mix, not production.
- Lastseen has one provider today: PostgreSQL. Other providers are requests, not
  features.
