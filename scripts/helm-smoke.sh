#!/usr/bin/env bash
# Installs the chart on a throwaway Kind cluster and checks rollout and RBAC.
set -euo pipefail

cluster="lastseen-helm-smoke"
ns="lastseen-system"
release="lastseen"
deploy="${release}-controller-manager"
sa="system:serviceaccount:${ns}:${deploy}"
lease="a9b8c441.lastseen-operator.github.io"
group="security.lastseen-operator.github.io"
image_repo="lastseen-operator"
image_tag="helm-smoke"
wait="${SMOKE_WAIT:-180s}"
KIND="${KIND:-kind}"
CONTAINER_TOOL="${CONTAINER_TOOL:-docker}"

for tool in "${KIND}" "${CONTAINER_TOOL}" kubectl helm; do
  command -v "${tool}" >/dev/null 2>&1 || { echo "helm-smoke: ${tool} is not installed" >&2; exit 1; }
done

mkdir -p "${TMPDIR:-/tmp}"
tmp="$(mktemp -d)"
export KUBECONFIG="${tmp}/kubeconfig"
created=0

cleanup() {
  status=$?
  if [ "${created}" -eq 1 ]; then
    if [ "${status}" -ne 0 ]; then
      echo "helm-smoke: FAILED, diagnostics follow" >&2
      kubectl -n "${ns}" get pods -o wide >&2 || true
      kubectl -n "${ns}" logs "deploy/${deploy}" --tail=30 >&2 || true
    fi
    "${KIND}" delete cluster --name "${cluster}" || true
  fi
  rm -rf "${tmp}"
  exit "${status}"
}
trap cleanup EXIT

if "${KIND}" get clusters 2>/dev/null | grep -qx "${cluster}"; then
  echo "helm-smoke: cluster ${cluster} already exists. Delete it: kind delete cluster --name ${cluster}" >&2
  exit 1
fi

# Build before creating the cluster to keep peak memory low.
"${CONTAINER_TOOL}" build ${BASE_IMAGE:+--build-arg "BASE_IMAGE=${BASE_IMAGE}"} -t "${image_repo}:${image_tag}" .

created=1
"${KIND}" create cluster --name "${cluster}" --kubeconfig "${KUBECONFIG}" --wait "${wait}" \
  ${KIND_NODE_IMAGE:+--image "${KIND_NODE_IMAGE}"}
"${KIND}" load docker-image "${image_repo}:${image_tag}" --name "${cluster}"

helm install "${release}" charts/lastseen --namespace "${ns}" --create-namespace \
  --set "image.repository=${image_repo}" --set "image.tag=${image_tag}" --set image.pullPolicy=Never \
  --wait --timeout "${wait}"
kubectl -n "${ns}" rollout status "deploy/${deploy}" --timeout="${wait}"

# Readiness does not depend on leadership, so check that the Lease was acquired.
holder=""
for _ in $(seq 1 60); do
  holder="$(kubectl -n "${ns}" get lease "${lease}" -o 'jsonpath={.spec.holderIdentity}' 2>/dev/null || true)"
  [ -n "${holder}" ] && break
  sleep 1
done
[ -n "${holder}" ] || { echo "helm-smoke: leader election Lease was never acquired" >&2; exit 1; }

failures=0
# $1 = expected yes|no, rest = kubectl auth can-i arguments
can() {
  want="$1"
  shift
  got="$(kubectl auth can-i "$@" --as="${sa}" 2>/dev/null || true)"
  if [ "${got%% *}" = "${want}" ]; then
    echo "ok   ${want}  $*"
  else
    echo "FAIL want=${want} got=${got:-<none>}  $*"
    failures=$((failures + 1))
  fi
}

can yes get secrets -n "${ns}"
can yes get pods -n default
can yes list pods -n default
can yes list deployments.apps --all-namespaces
can yes list cronjobs.batch --all-namespaces
can yes watch "credentialrotations.${group}" --all-namespaces
can yes watch "providerconfigs.${group}"
can yes patch "credentialrotations.${group}" --subresource=status -n default
can yes create events -n default
can yes update leases.coordination.k8s.io -n "${ns}"

can no list secrets -n "${ns}"
can no watch secrets -n "${ns}"
can no create secrets -n "${ns}"
can no update secrets -n "${ns}"
can no patch secrets -n "${ns}"
can no delete secrets -n "${ns}"
can no get secrets -n default
can no get secrets -n kube-system
can no list secrets --all-namespaces
can no delete pods -n default
can no create pods -n default
can no patch deployments.apps -n default
can no update cronjobs.batch -n default
can no update "credentialrotations.${group}" -n default
can no delete "credentialrotations.${group}" -n default
can no update leases.coordination.k8s.io -n default

[ "${failures}" -eq 0 ] || { echo "helm-smoke: ${failures} RBAC check(s) failed" >&2; exit 1; }

# Give informers a moment to start, then look for permission errors.
sleep 10
logs="$(kubectl -n "${ns}" logs "deploy/${deploy}")"
if grep -qi 'forbidden' <<<"${logs}"; then
  grep -i 'forbidden' <<<"${logs}" >&2
  echo "helm-smoke: the manager logged permission errors" >&2
  exit 1
fi

helm uninstall "${release}" --namespace "${ns}" --wait --timeout "${wait}"
if kubectl get clusterrole "${release}-manager-role" >/dev/null 2>&1; then
  echo "helm-smoke: ClusterRole survived helm uninstall" >&2
  exit 1
fi
kubectl get crd "credentialrotations.${group}" >/dev/null # Helm keeps CRDs by design.

echo "helm-smoke: ok"
