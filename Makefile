# Image URL to use all building/pushing image targets
IMG ?= controller:latest
# YEAR defines the year value used for substituting the YEAR placeholder in the boilerplate header.
YEAR ?= $(shell date +%Y)

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# GOFLAGS limits parallel compile/test processes. -p=1 stops several envtest API
# servers from running at once and thrashing swap on a 4 GB VM.
# CI can override it, e.g. make test GOFLAGS=
GOFLAGS ?= -p=1

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	"$(CONTROLLER_GEN)" rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt",year=$(YEAR) paths="./..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest check-rbac ## Run tests.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $(GOFLAGS) $$(go list ./... | grep -v /e2e) -coverprofile cover.out

# TODO(user): To use a different vendor for e2e tests, modify the setup under 'tests/e2e'.
# The default setup assumes Kind is pre-installed and builds/loads the Manager Docker image locally.
# kubectl kuberc is disabled by default for test isolation; enable with:
# - KUBECTL_KUBERC=true
# CertManager is installed by default; skip with:
# - CERT_MANAGER_INSTALL_SKIP=true
KIND_CLUSTER ?= lastseen-test-e2e

.PHONY: setup-test-e2e
setup-test-e2e: ## Set up a Kind cluster for e2e tests if it does not exist
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@case "$$($(KIND) get clusters)" in \
		*"$(KIND_CLUSTER)"*) \
			echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation." ;; \
		*) \
			echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
			$(KIND) create cluster --name $(KIND_CLUSTER) ;; \
	esac

.PHONY: test-e2e
test-e2e: setup-test-e2e manifests generate fmt vet ## Run the e2e tests. Expected an isolated environment using Kind.
	KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test $(GOFLAGS) -tags=e2e ./test/e2e/ -v -ginkgo.v
	$(MAKE) cleanup-test-e2e

.PHONY: cleanup-test-e2e
cleanup-test-e2e: ## Tear down the Kind cluster used for e2e tests
	@$(KIND) delete cluster --name $(KIND_CLUSTER)

.PHONY: lint
lint: golangci-lint ## Run golangci-lint linter
	"$(GOLANGCI_LINT)" run

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	"$(GOLANGCI_LINT)" run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

##@ Build

.PHONY: build
build: manifests generate fmt vet build-cli ## Build manager binary and the kubectl-lastseen CLI.
	go build -o bin/manager cmd/main.go

CLI_VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build-cli
build-cli: ## Build the read-only kubectl-lastseen CLI into the local bin directory.
	mkdir -p "$(LOCALBIN)"
	go build -ldflags "-X main.version=$(CLI_VERSION)" -o "$(LOCALBIN)/kubectl-lastseen" ./cmd/kubectl-lastseen
	ln -sf kubectl-lastseen "$(LOCALBIN)/lastseen"

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/main.go

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# Override BASE_IMAGE to build from another registry, e.g.
# make docker-build IMG=<img> BASE_IMAGE=docker.io/library/golang:1.26
.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	# copy existing Dockerfile and insert --platform=${BUILDPLATFORM} into Dockerfile.cross, and preserve the original Dockerfile
	sed -e '1 s/\(^FROM\)/FROM --platform=\$$\{BUILDPLATFORM\}/; t' -e ' 1,// s//FROM --platform=\$$\{BUILDPLATFORM\}/' Dockerfile > Dockerfile.cross
	- $(CONTAINER_TOOL) buildx create --name lastseen-builder
	$(CONTAINER_TOOL) buildx use lastseen-builder
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) --tag ${IMG} -f Dockerfile.cross .
	- $(CONTAINER_TOOL) buildx rm lastseen-builder
	rm Dockerfile.cross

.PHONY: build-installer
build-installer: manifests generate kustomize ## Generate a consolidated YAML with CRDs and deployment.
	mkdir -p dist
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default > dist/install.yaml

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy
undeploy: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint

## Tool Versions
KUSTOMIZE_VERSION ?= v5.8.1
CONTROLLER_TOOLS_VERSION ?= v0.22.0

#ENVTEST_VERSION is the controller-runtime version to use for setup-envtest, derived from go.mod
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v")

# Pinned (see docs/VERIFICATION_RESULTS.md, rows 1c and 1k). CEL validation runs inside the
# kube-apiserver binary that envtest starts, not in the k8s.io/api version in go.mod.
ENVTEST_K8S_VERSION ?= 1.37

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.13.1
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@test -f .custom-gcl.yml && { \
		echo "Building custom golangci-lint with plugins..." && \
		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
	} || true

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef

##@ Safety checks

.PHONY: check-rbac
check-rbac: manifests ## Fail if the generated RBAC is wider than docs/adr/001 allows.
	hack/check-rbac_test.sh
	hack/check-rbac.sh

##@ Vulnerability scan

GOVULNCHECK ?= $(LOCALBIN)/govulncheck
GOVULNCHECK_VERSION ?= v1.10.0

.PHONY: govulncheck
govulncheck: $(GOVULNCHECK) ## Download govulncheck locally if necessary.
$(GOVULNCHECK): $(LOCALBIN)
	$(call go-install-tool,$(GOVULNCHECK),golang.org/x/vuln/cmd/govulncheck,$(GOVULNCHECK_VERSION))

.PHONY: vuln
vuln: govulncheck ## Scan dependencies and code for known vulnerabilities.
	"$(GOVULNCHECK)" ./...

##@ Development and smoke tests

DEV_CLUSTER ?= lastseen-dev
# Optional: pin the Kind node image, for example KIND_NODE_IMAGE=kindest/node:<tag>. No default is pinned yet.
KIND_NODE_IMAGE ?=
DEV_BANNER = WARNING: make dev is for local development only -- in-cluster RBAC is NOT verified (use make kind-smoke to verify RBAC).

.PHONY: dev
dev: manifests generate ## Run the manager from your host against a local Kind cluster. Does NOT verify RBAC; use make kind-smoke.
	@echo "$(DEV_BANNER)"
	@command -v $(KIND) >/dev/null 2>&1 || { echo "Kind is not installed. Please install Kind manually."; exit 1; }
	@if $(KIND) get clusters 2>/dev/null | grep -qx '$(DEV_CLUSTER)'; then \
		echo "Kind cluster '$(DEV_CLUSTER)' already exists. Skipping creation."; \
	else \
		echo "Creating Kind cluster '$(DEV_CLUSTER)'..."; \
		$(KIND) create cluster --name $(DEV_CLUSTER) $(if $(KIND_NODE_IMAGE),--image $(KIND_NODE_IMAGE)); \
	fi
	$(KUBECTL) config use-context kind-$(DEV_CLUSTER)
	$(MAKE) install
	$(KUBECTL) create namespace lastseen-system --dry-run=client -o yaml | $(KUBECTL) apply -f -
	@echo "$(DEV_BANNER)"
	@echo "Running out-of-cluster with your kubeconfig credentials, not the operator ServiceAccount."
	POD_NAMESPACE=lastseen-system go run $(GOFLAGS) ./cmd/main.go --shadow-mode=true

.PHONY: kind-smoke
kind-smoke: ## In-cluster smoke test on a throwaway single-node Kind cluster; verifies RBAC and read-only behaviour.
	@test -x scripts/kind-smoke.sh || { echo "scripts/kind-smoke.sh is missing or not executable."; exit 1; }
	GOFLAGS="$(GOFLAGS)" ./scripts/kind-smoke.sh

.PHONY: test-integrations-kind
test-integrations-kind: ## Ecosystem integration test on a throwaway Kind cluster (ESO producer interplay, GitOps server-side apply). Does not install ESO, Reloader, Argo CD, Flux or Vault.
	@test -x scripts/test-integrations.sh || { echo "scripts/test-integrations.sh is missing or not executable."; exit 1; }
	GOFLAGS="$(GOFLAGS)" ./scripts/test-integrations.sh

##@ Benchmark

BENCH_SEED ?= 20261211
BENCH_COMMIT = $(shell git rev-parse HEAD 2>/dev/null || echo unknown)$(shell git diff --quiet HEAD -- . ':!docs/benchmarks' 2>/dev/null || echo -dirty)

.PHONY: bench
bench: ## Run the full falsification benchmark (30 trials x 4 families) and write docs/benchmarks/{results.json,RESULTS.md}.
	go run $(GOFLAGS) ./bench/cmd/lastseen-bench --trials-per-family=30 --seed=$(BENCH_SEED) --out=docs/benchmarks --commit="$(BENCH_COMMIT)"

.PHONY: bench-smoke
bench-smoke: ## Fast in-memory benchmark gate for PRs (5 trials x 4 families, no files written).
	go run $(GOFLAGS) ./bench/cmd/lastseen-bench --trials-per-family=5 --seed=$(BENCH_SEED) --commit="$(BENCH_COMMIT)"

##@ Demo

.PHONY: demo demo-clean
demo: ## Run the reproducible 3am-cronjob demo (needs kind, or use run.sh --use-current-context).
	./demo/3am-cronjob/run.sh

demo-clean: ## Delete the kind cluster 'lastseen-demo' if kind is installed.
	@if command -v $(KIND) >/dev/null 2>&1; then \
		$(KIND) delete cluster --name lastseen-demo; \
	else \
		echo "kind is not installed; nothing to clean."; \
	fi

.PHONY: vuln-local
vuln-local: govulncheck ## Scan only cmd and internal (lighter on a small VM). CI keeps the full vuln target.
	"$(GOVULNCHECK)" ./cmd/... ./internal/...

.PHONY: test-integration-pg
test-integration-pg: ## Run live PostgreSQL integration tests against a throwaway TLS postgres:17-alpine container.
	@set -euo pipefail; \
	cid=""; \
	tmpdir="$$(mktemp -d)"; \
	cleanup() { \
		if [ -n "$$cid" ]; then $(CONTAINER_TOOL) rm -f "$$cid" >/dev/null 2>&1 || true; fi; \
		rm -rf "$$tmpdir"; \
	}; \
	trap cleanup EXIT; \
	pg_pass="$$(openssl rand -hex 16)"; \
	mon_pass="$$(openssl rand -hex 16)"; \
	unpriv_pass="$$(openssl rand -hex 16)"; \
	app_pass="$$(openssl rand -hex 16)"; \
	openssl req -x509 -newkey rsa:2048 -nodes \
		-keyout "$$tmpdir/server.key" -out "$$tmpdir/server.crt" \
		-days 1 -subj "/CN=localhost" >/dev/null 2>&1; \
	chmod 644 "$$tmpdir/server.crt" "$$tmpdir/server.key"; \
	cid="$$($(CONTAINER_TOOL) run -d --rm --memory=256m \
		-p 127.0.0.1:0:5432 \
		-e POSTGRES_DB=lastseen_test \
		-e POSTGRES_PASSWORD="$$pg_pass" \
		-v "$$tmpdir:/certs:ro" \
		postgres:17-alpine \
		sh -ec 'cp /certs/server.crt /certs/server.key /tmp/ && chown postgres:postgres /tmp/server.crt /tmp/server.key && chmod 600 /tmp/server.key && exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/server.crt -c ssl_key_file=/tmp/server.key')"; \
	pg_port="$$($(CONTAINER_TOOL) port "$$cid" 5432/tcp | head -n1 | awk -F: '{print $$NF}')"; \
	ready=0; \
	for _ in $$(seq 1 30); do \
		if $(CONTAINER_TOOL) exec "$$cid" pg_isready -h 127.0.0.1 -U postgres -d lastseen_test >/dev/null 2>&1; then \
			ready=1; break; \
		fi; \
		sleep 1; \
	done; \
	if [ "$$ready" -ne 1 ]; then echo "postgres:17-alpine did not become ready in time" >&2; exit 1; fi; \
	printf "CREATE ROLE lastseen_monitor LOGIN PASSWORD '%s';\nGRANT pg_read_all_stats TO lastseen_monitor;\nCREATE ROLE lastseen_unpriv LOGIN PASSWORD '%s';\nCREATE ROLE payments_app LOGIN PASSWORD '%s';\n" \
		"$$mon_pass" "$$unpriv_pass" "$$app_pass" | \
		$(CONTAINER_TOOL) exec -i -e PGPASSWORD="$$pg_pass" "$$cid" \
			psql -U postgres -d lastseen_test -v ON_ERROR_STOP=1 >/dev/null; \
	LASTSEEN_PG_HOST=127.0.0.1 \
	LASTSEEN_PG_PORT="$$pg_port" \
	LASTSEEN_PG_DB=lastseen_test \
	LASTSEEN_PG_SSLMODE=require \
	LASTSEEN_PG_USER=lastseen_monitor \
	LASTSEEN_PG_PASSWORD="$$mon_pass" \
	LASTSEEN_PG_IDENTITY=payments_app \
	LASTSEEN_PG_IDENTITY_PASSWORD="$$app_pass" \
	LASTSEEN_PG_UNPRIV_USER=lastseen_unpriv \
	LASTSEEN_PG_UNPRIV_PASSWORD="$$unpriv_pass" \
	go test $(GOFLAGS) -race -tags integration -v ./internal/provider/postgres/...

##@ Release

.PHONY: sync-chart
sync-chart: manifests ## Regenerate the Helm chart CRDs and RBAC rules from config/.
	hack/sync-chart.sh

.PHONY: verify-release
verify-release: sync-chart ## Lint and render the chart, check its RBAC, and dry-run the release build.
	hack/verify-release.sh

.PHONY: helm-smoke
helm-smoke: ## Install the chart on a throwaway Kind cluster and check rollout and RBAC.
	@test -x scripts/helm-smoke.sh || { echo "scripts/helm-smoke.sh is missing or not executable."; exit 1; }
	./scripts/helm-smoke.sh

##@ Documentation

DOCS_VENV ?= .venv-docs
DOCS_PYTHON3 ?= python3
DOCS_BIN := $(DOCS_VENV)/bin

.PHONY: docs-venv
docs-venv: $(DOCS_BIN)/mkdocs ## Create the Python virtual environment for the docs toolchain.

$(DOCS_BIN)/mkdocs: hack/docs-requirements.txt
	$(DOCS_PYTHON3) -m venv $(DOCS_VENV)
	$(DOCS_BIN)/pip install --quiet --disable-pip-version-check -r hack/docs-requirements.txt
	@touch $@

.PHONY: sync-docs
sync-docs: manifests docs-venv ## Regenerate docs/reference/*.md from config/crd/bases.
	./hack/sync-crd-docs.sh

.PHONY: docs-drift
docs-drift: docs-venv ## Fail if docs/reference/*.md is out of date with the CRDs.
	./hack/sync-crd-docs.sh --check

.PHONY: docs-build
docs-build: docs-drift ## Check CRD reference drift, then build the site with mkdocs --strict.
	$(DOCS_BIN)/mkdocs build --strict

.PHONY: docs-serve
docs-serve: docs-venv ## Serve the docs locally at http://127.0.0.1:8000.
	$(DOCS_BIN)/mkdocs serve

.PHONY: quickstart-test
quickstart-test: ## Run docs/quickstart.md on a throwaway Kind cluster (the doc is the test).
	./scripts/test-quickstart.sh
