# Verification results (Day 0)

Status definitions:
- CONFIRMED: primary source or reproducible command output, with URL/command and date.
- REFUTED: the same kind of evidence shows the assumption is wrong.
- UNVERIFIED: anything else, including "an agent said so".

| Item | Question | Status | Evidence (URL or command) | Date checked | Notes / owner |
|------|----------|--------|---------------------------|--------------|---------------|
| 1a | Is the project name free to use? | UNVERIFIED | `lastseen-operator`: 0 results on GitHub repo search, pkg.go.dev, Artifact Hub, CNCF landscape (see 1a search log). Plain `lastseen` is taken as a GitHub org name | 2026-12-02 | Name is final by owner decision. Trademark searches (USPTO, EUIPO, WIPO, IP India) not done; no fallback names chosen. Accepted risk. Varun |
| 1b | Do existing tools already provide "safe to revoke" evidence gating? | UNVERIFIED | Docs read 2026-12-02: developer.hashicorp.com/vault/docs/concepts/lease; external-secrets.io/latest/api/externalsecret/; github.com/stakater/Reloader; cert-manager.io/docs/usage/certificate/; Secrets Store CSI Driver rotation topic (old commit, alpha); github.com/spiffe/spire/issues/1934 | 2026-12-02 | No evidence gating found in pages read for any of the six. Absence claim: one or two pages per tool, not full docs or source. SPIRE sources mostly secondary. Closest signals: Vault lease renewal, CSI SecretProviderClassPodStatus. Varun |
| 1c | CEL GA version; envtest default | CONFIRMED | CEL stable in v1.29: https://www.kubernetes.dev/resources/keps/2876/ . go.mod has k8s.io/api v0.37.0; Makefile lines 204-208 map it to 1.37; `ls bin/k8s` showed 1.37.0-linux-amd64 | 2026-12-02 | Pin (min/max supported K8s, min >= 1.29) is a Day 1 ADR decision. Varun |
| 1d | golangci-lint major version and config format in scaffold | CONFIRMED | Makefile pins v2.13.1; `.golangci.yml` starts with `version: "2"` | 2026-12-02 | Upstream latest version not checked, only what the scaffold uses. |
| 1e | Does `kubebuilder create api` support a namespaced flag? | CONFIRMED | `kubebuilder create api --help` on kubebuilder v4.16.0 | 2026-12-02 | `--namespaced` exists, default true. Use `--namespaced=false` for ProviderConfig. |
| 1f | ESO served API versions and storage version | CONFIRMED | CRD bundle fetched 2026-12-02 from github.com/external-secrets/external-secrets main, deploy/crds/bundle.yaml (output in ~/probe-evidence.txt) | 2026-12-02 | ExternalSecret, SecretStore, ClusterSecretStore, ClusterExternalSecret: v1 served and storage, v1beta1 not served. PushSecret, ClusterPushSecret and generators: v1alpha1 only. main branch, not a release tag. |
| 1g | Are ephemeralContainers accepted in a PodTemplateSpec? | CONFIRMED | kubectl apply --dry-run=server of a Deployment with ephemeralContainers on kind, plus a real apply and ReplicaSet events | 2026-12-03 | RESULT: write exactly what the API server returned and what the ReplicaSet events said |
| 1h | CNCF Sandbox requirements and due-diligence checklist | UNVERIFIED | Not yet checked | 2026-12-02 | github.com/cncf/sandbox. Varun |
| 1i | OpenSSF Best Practices "passing" criteria | UNVERIFIED | Not yet checked | 2026-12-02 | bestpractices.dev. Varun |
| 1j | Does `kubebuilder init` accept a non-empty directory? | CONFIRMED | kubebuilder v4.16.0 init in a dir containing docs/a.md: warning, exit code 0, a.md kept | 2026-12-02 | Warns it may overwrite existing files. Tested only a docs/ folder with one file; .git and root README/AGENTS collisions not tested. |
| 1k | Does kubebuilder accept a hyphenated domain, and what namespace/prefix does it derive? | CONFIRMED | init --domain lastseen-operator.github.io in dir lastseen-operator; create api --group security; groupversion_info.go has Group security.lastseen-operator.github.io; config/default/kustomization.yaml has namespace lastseen-operator-system and namePrefix lastseen-operator-; init --help lists --project-name | 2026-12-02 | Scaffold only, not yet applied to an API server (Day 1 make install). Defaults come from directory name unless --project-name is passed. Probe B: --project-name lastseen gives namespace lastseen-system, namePrefix lastseen-, PROJECT projectName: lastseen. |
| 1l | Can the manager read a Secret with only get RBAC using an uncached reader, and does a controller-gen RBAC marker with a namespace parameter generate a Role? | UNVERIFIED | Not yet checked | 2026-12-02 | Needed by ADR 001 section 3. Check controller-runtime and controller-gen docs, then confirm in code (Day 1 or 3). Varun |
| 1m | Does CRD CEL validation offer now()? | CONFIRMED | Applied a throwaway CRD with the rule self <= now() on kind | 2026-12-03 | RESULT: write the exact error, or state that it was accepted |
| 1n | Is logr WithCallDepth additive, and can a wrapping sink avoid initialising its inner sink twice? | CONFIRMED | logr CallDepthLogSink documentation (successive calls are additive); TestLogSinkAttributesTheCallerNotTheWrapper passes against funcr caller output | 2026-12-04 | The wrapper does not forward Init and adds WithCallDepth(1) once at construction. Valid only for a sink taken from an already-initialised logger. |

## Evidence log
```
Wed Dec  2 08:20:58 AM UTC 2026
go version go1.26.5 linux/amd64
KubeBuilder:          v4.16.0
Kubernetes:           1.37.0
Git Commit:           4d01fcdf146e4d832fc973ef95684a00bcf0f0c0
Build Date:           2026-09-10T09:30:36Z
Go OS/Arch:           linux/amd64
=== init ===
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m Get controller runtime 
[36mINFO[0m Update dependencies 
Next: define a resource with:
$ kubebuilder create api
=== 1e: namespaced flag ===
  # Create a namespaced API resource and controller
  kubebuilder create api --group crew --version v1 --kind Admiral --namespaced=false --controller=false
      --namespaced                   Resource is namespaced by default; use --namespaced=false to create a cluster-scoped resource (default true)
=== 1c: envtest version ===
64:	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $$(go list ./... | grep -v /e2e) -coverprofile cover.out
204:#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
205:ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
206:  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
222:	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
223:	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
224:		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
=== 1d: golangci-lint ===
98:lint: golangci-lint ## Run golangci-lint linter
99:	"$(GOLANGCI_LINT)" run
102:lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
103:	"$(GOLANGCI_LINT)" run --fix
106:lint-config: golangci-lint ## Verify golangci-lint linter configuration
107:	"$(GOLANGCI_LINT)" config verify
193:GOLANGCI_LINT = $(LOCALBIN)/golangci-lint
209:GOLANGCI_LINT_VERSION ?= v2.13.1
233:.PHONY: golangci-lint
234:golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
235:$(GOLANGCI_LINT): $(LOCALBIN)
236:	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
238:		echo "Building custom golangci-lint with plugins..." && \
239:		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
240:		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
.golangci.yml
[33mWARN[0m The target directory is not empty. Scaffolding may overwrite existing files or cause conflicts. It is recommended to initialize in an empty directory. 
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m Get controller runtime 
[36mINFO[0m Update dependencies 
Next: define a resource with:
$ kubebuilder create api
exit code: 0
1.37.0-linux-amd64
```

## 1a search log

| Date | Site | Search term | Result |
|------|------|-------------|--------|
| 2026-12-02 | github.com/lastseen (profile URL) | lastseen | 404 page while signed in; no visible user or org with this name |
| 2026-12-02 | site | term | what you saw |
| 2026-12-02 | org name form | lastseen-operator | No "already taken" error shown; form offers github.com/lastseen-operator. Appears available, not yet created |
| 2026-12-02 | github.com search "lastseen-operator" (all types) | lastseen-operator | 0 repos, 0 users, 0 packages, 0 topics, 0 code. Text-only hits: 814 issues, 2k PRs, 1.8k+ commits, 84 wikis, 9 discussions, 7 AI resources (not reviewed) |

## Evidence log (addendum)
```
=== probe A: default project name ===
Wed Dec  2 09:07:38 AM UTC 2026
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m Get controller runtime 
[36mINFO[0m Update dependencies 
Next: define a resource with:
$ kubebuilder create api
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m api/v1alpha1/credentialrotation_types.go 
[36mINFO[0m api/v1alpha1/groupversion_info.go 
[36mINFO[0m Update dependencies 
[36mINFO[0m Running make 
mkdir -p "/tmp/lastseen-operator/bin"
Downloading sigs.k8s.io/controller-tools/cmd/controller-gen@v0.22.0
"/tmp/lastseen-operator/bin/controller-gen" object:headerFile="hack/boilerplate.go.txt",year=2026 paths="./..."
Next: implement your new API and generate the manifests (e.g. CRDs,CRs) with:
$ make manifests
PROJECT:6:domain: lastseen-operator.github.io
PROJECT:15:  domain: lastseen-operator.github.io
api/v1alpha1/groupversion_info.go:19:// +groupName=security.lastseen-operator.github.io
api/v1alpha1/groupversion_info.go:31:	SchemeGroupVersion = schema.GroupVersion{Group: "security.lastseen-operator.github.io", Version: "v1alpha1"}
2:namespace: lastseen-operator-system
9:namePrefix: lastseen-operator-
=== probe B: --project-name lastseen ===
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m Get controller runtime 
[36mINFO[0m Update dependencies 
Next: define a resource with:
$ kubebuilder create api
2:namespace: lastseen-system
9:namePrefix: lastseen-
9:projectName: lastseen
```
| 2026-12-02 | github.com/account/organizations/new | lastseen-operator | Organization created; github.com/lastseen-operator loads. Free plan, owner coderv1304, sole owner |

## Evidence log (addendum)
```
=== probe A: default project name ===
Wed Dec  2 09:07:38 AM UTC 2026
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m Get controller runtime 
[36mINFO[0m Update dependencies 
Next: define a resource with:
$ kubebuilder create api
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m api/v1alpha1/credentialrotation_types.go 
[36mINFO[0m api/v1alpha1/groupversion_info.go 
[36mINFO[0m Update dependencies 
[36mINFO[0m Running make 
mkdir -p "/tmp/lastseen-operator/bin"
Downloading sigs.k8s.io/controller-tools/cmd/controller-gen@v0.22.0
"/tmp/lastseen-operator/bin/controller-gen" object:headerFile="hack/boilerplate.go.txt",year=2026 paths="./..."
Next: implement your new API and generate the manifests (e.g. CRDs,CRs) with:
$ make manifests
PROJECT:6:domain: lastseen-operator.github.io
PROJECT:15:  domain: lastseen-operator.github.io
api/v1alpha1/groupversion_info.go:19:// +groupName=security.lastseen-operator.github.io
api/v1alpha1/groupversion_info.go:31:	SchemeGroupVersion = schema.GroupVersion{Group: "security.lastseen-operator.github.io", Version: "v1alpha1"}
2:namespace: lastseen-operator-system
9:namePrefix: lastseen-operator-
=== probe B: --project-name lastseen ===
[36mINFO[0m Writing kustomize manifests for you to edit... 
[36mINFO[0m Writing scaffold for you to edit... 
[36mINFO[0m Get controller runtime 
[36mINFO[0m Update dependencies 
Next: define a resource with:
$ kubebuilder create api
2:namespace: lastseen-system
9:namePrefix: lastseen-
9:projectName: lastseen
=== 1f: ESO CRD versions ===
=== 1f: ESO CRD versions ===
8:  name: clusterexternalsecrets.external-secrets.io
1642:  name: clusterpushsecrets.external-secrets.io
2334:  name: clustersecretstores.external-secrets.io
14083:  name: externalsecrets.external-secrets.io
15486:  name: pushsecrets.external-secrets.io
16138:  name: secretstores.external-secrets.io
27887:  name: acraccesstokens.generators.external-secrets.io
28096:  name: beyondtrustworkloadcredentialsdynamicsecrets.generators.external-secrets.io
28309:  name: cloudsmithaccesstokens.generators.external-secrets.io
28402:  name: clustergenerators.generators.external-secrets.io
31008:  name: ecrauthorizationtokens.generators.external-secrets.io
31203:  name: fakes.generators.external-secrets.io
31269:  name: gcraccesstokens.generators.external-secrets.io
31530:  name: generatorstates.generators.external-secrets.io
31638:  name: githubaccesstokens.generators.external-secrets.io
31812:  name: gitlabdeploytokens.generators.external-secrets.io
31961:  name: grafanas.generators.external-secrets.io
32101:  name: mfas.generators.external-secrets.io
32194:  name: passwords.generators.external-secrets.io
32317:  name: quayaccesstokens.generators.external-secrets.io
32406:  name: sshkeys.generators.external-secrets.io
32478:  name: stssessiontokens.generators.external-secrets.io
32684:  name: uuids.generators.external-secrets.io
32735:  name: vaultdynamicsecrets.generators.external-secrets.io
33752:  name: webhooks.generators.external-secrets.io
=== 1f: ESO CRD versions (retry) ===
8:  name: clusterexternalsecrets.external-secrets.io
32:      name: v1
896:      served: true
897:      storage: true
911:      name: v1beta1
1630:      served: false
1631:      storage: false
1642:  name: clusterpushsecrets.external-secrets.io
1661:      name: v1alpha1
2322:      served: true
2323:      storage: true
2334:  name: clustersecretstores.external-secrets.io
2361:      name: v1
9872:      served: true
9873:      storage: true
9890:      name: v1beta1
14071:      served: false
14072:      storage: false
14083:  name: externalsecrets.external-secrets.io
14116:      name: v1
14859:      served: true
14860:      storage: true
14883:      name: v1beta1
15474:      served: false
15475:      storage: false
15486:  name: pushsecrets.external-secrets.io
15510:      name: v1alpha1
16126:      served: true
16127:      storage: true
16138:  name: secretstores.external-secrets.io
16165:      name: v1
23676:      served: true
23677:      storage: true
23694:      name: v1beta1
27875:      served: false
27876:      storage: false
27887:  name: acraccesstokens.generators.external-secrets.io
27900:    - name: v1alpha1
28084:      served: true
28085:      storage: true
28096:  name: beyondtrustworkloadcredentialsdynamicsecrets.generators.external-secrets.io
28109:    - name: v1alpha1
28297:      served: true
28298:      storage: true
28309:  name: cloudsmithaccesstokens.generators.external-secrets.io
28322:    - name: v1alpha1
28390:      served: true
28391:      storage: true
28402:  name: clustergenerators.generators.external-secrets.io
28415:    - name: v1alpha1
30996:      served: true
30997:      storage: true
31008:  name: ecrauthorizationtokens.generators.external-secrets.io
31021:    - name: v1alpha1
31191:      served: true
31192:      storage: true
31203:  name: fakes.generators.external-secrets.io
31216:    - name: v1alpha1
31257:      served: true
31258:      storage: true
31269:  name: gcraccesstokens.generators.external-secrets.io
31282:    - name: v1alpha1
31518:      served: true
31519:      storage: true
31530:  name: generatorstates.generators.external-secrets.io
31552:      name: v1alpha1
31627:      served: true
31628:      storage: true
31638:  name: githubaccesstokens.generators.external-secrets.io
31651:    - name: v1alpha1
31800:      served: true
31801:      storage: true
31812:  name: gitlabdeploytokens.generators.external-secrets.io
31825:    - name: v1alpha1
31949:      served: true
31950:      storage: true
31961:  name: grafanas.generators.external-secrets.io
31974:    - name: v1alpha1
32089:      served: true
32090:      storage: true
```
