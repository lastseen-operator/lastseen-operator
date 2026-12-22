# Verification results

Status definitions:
- **CONFIRMED**: Primary source or reproducible command output with command and date.
- **UNVERIFIED**: Not yet checked or requires external registry/trademark search.

| Item | Question | Status | Evidence (URL or command) | Date checked | Notes |
|------|----------|--------|---------------------------|--------------|-------|
| 1a | Is the project name free to use? | UNVERIFIED | GitHub org `lastseen-operator` created (`https://github.com`); 0 collisions on `pkg.go.dev` and Artifact Hub at creation | 2026-12-02 | Formal trademark searches (USPTO, EUIPO, WIPO, IP India) not yet run; accepted risk for `v0.x`. |
| 1b | Do existing tools already provide "safe to revoke" evidence gating? | CONFIRMED | Reviewed HashiCorp Vault leases, External Secrets Operator, Stakater Reloader, cert-manager, Secrets Store CSI Driver, and SPIFFE/SPIRE (see [docs/COMPARISON.md](COMPARISON.md)) | 2026-12-02 | Existing tools handle secret generation, syncing, or pod restarts; none gates upstream revocation on combined rollout + database session evidence. |
| 1c | CEL GA version and `envtest` default | CONFIRMED | Kubernetes CEL validation GA since v1.29 (KEP-2876); `go.mod` targets `k8s.io/api` v0.37.0 (`bin/k8s/1.37.0-linux-amd64`) | 2026-12-02 | CRD CEL rules enforce immutable fields, distinct `keyMapping` fields, and `minObservationWindow >= 1m`. |
| 1d | `golangci-lint` major version and config format | CONFIRMED | `Makefile` pins `v2.13.1`; `.golangci.yml` uses `version: "2"` | 2026-12-02 | Verified via `make lint-config`. |
| 1e | Cluster-scoped `ProviderConfig` CRD generation | CONFIRMED | `kubebuilder create api --namespaced=false` (`kubebuilder` v4.16.0) | 2026-12-02 | `ProviderConfig` is cluster-scoped; `CredentialRotation` is namespace-scoped. |
| 1f | External Secrets Operator served API versions | CONFIRMED | Inspected `external-secrets/external-secrets` `deploy/crds/bundle.yaml`: `ExternalSecret` serves `v1` (and `v1beta1` in older clusters) | 2026-12-02 | `internal/discovery` checks both `v1` and `v1beta1` dynamically via RESTMapper and fails closed on discovery errors (`TestFindExternalSecretProducers*`). |
| 1g | Are `ephemeralContainers` accepted in a `PodTemplateSpec`? | CONFIRMED | Kubernetes API server validation rejects `ephemeralContainers` in workload pod templates; `InspectPodTemplate` ignores them while `InspectPodSpec` inspects live Pods | 2026-12-03 | Covered by unit tests in `internal/discovery/podspec_test.go` (`TestEphemeralContainers`). |
| 1h | Uncached `get`-only Secret read in operator namespace | CONFIRMED | `mgr.GetAPIReader()` reads `ProviderConfig.spec.adminSecretRef` via namespaced `Role` (`get` on `secrets` in `lastseen-system` only) | 2026-12-05 | Verified in `internal/controller/reconcile_test.go` and `hack/check-rbac.sh`. |
| 1i | Fail-closed rollout on `nil` Pod `StartTime` and `KeyMapping` enforcement | CONFIRMED | `go test -p 1 -race ./internal/discovery/... ./internal/verdict/... ./internal/controller/...` | 2026-12-21 | Verified via `TestRolloutFailClosed`, `TestMatchClassify`, `TestEvaluate_KeyMappingEnforcement`, and `envtest` controller reconcile suite. |
| 1j | Documentation YAML schemas and relative Markdown links | CONFIRMED | `go test -v ./docs/...` (`TestAcceptedExamplesAreValid`, `TestRejectedExamplesAreRejected`, `TestStatusExamplesAreValid`, `TestRelativeLinksResolve`) | 2026-12-21 | Every YAML block is dry-run validated against the real CRDs via `envtest` and all relative links resolve. |
