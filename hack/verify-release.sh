#!/usr/bin/env bash
# Local release dry run. Nothing is published.
set -euo pipefail

chart="charts/lastseen"
ns="lastseen-system"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

step() { echo "==> $*"; }
die() { echo "verify-release: $*" >&2; exit 1; }

step "generated chart files match git"
git diff --quiet -- "${chart}/crds" "${chart}/files" \
  || die "generated chart files differ from git. Review, then: git add ${chart}"
untracked="$(git ls-files --others --exclude-standard -- "${chart}/crds" "${chart}/files")"
[ -z "${untracked}" ] || die "untracked generated files. Run: git add ${chart}"

step "helm lint"
helm lint "${chart}"

step "helm template and RBAC check"
hack/check-chart-rbac_test.sh
helm template lastseen "${chart}" --namespace "${ns}" >"${tmp}/default.yaml"
hack/check-chart-rbac.sh "${tmp}/default.yaml" "${ns}"
helm template lastseen "${chart}" --namespace "${ns}" \
  --set 'watchNamespaces={team-a,team-b}' --set serviceMonitor.enabled=true >"${tmp}/all.yaml"
hack/check-chart-rbac.sh "${tmp}/all.yaml" "${ns}"
grep -q -- '--watch-namespaces=team-a,team-b' "${tmp}/all.yaml" || die "watchNamespaces was not rendered"

if command -v ct >/dev/null 2>&1; then
  step "ct lint"
  ct lint --charts "${chart}" --validate-maintainers=false --check-version-increment=false
else
  step "ct not installed, skipped"
fi

if command -v goreleaser >/dev/null 2>&1 && [ -f .goreleaser.yaml ]; then
  step "goreleaser snapshot"
  goreleaser release --snapshot --clean
else
  step "go cross-build (goreleaser or .goreleaser.yaml not present)"
  for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
    os="${platform%/*}"
    arch="${platform#*/}"
    for target in manager:./cmd/main.go kubectl-lastseen:./cmd/kubectl-lastseen; do
      echo "    ${target%%:*} ${platform}"
      CGO_ENABLED=0 GOOS="${os}" GOARCH="${arch}" go build -trimpath -ldflags="-s -w" \
        -o "dist/${target%%:*}-${os}-${arch}" "${target#*:}"
    done
  done
fi

echo "verify-release: ok"
