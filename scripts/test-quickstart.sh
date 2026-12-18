#!/usr/bin/env bash
# The doc is the test.
#
# Extracts the fenced "bash quickstart-run" blocks from docs/quickstart.md,
# runs exactly those commands on a throwaway single-node Kind cluster, and checks
# that the run ends with a visible Blocked verdict, an explanation of which
# consumers were found, and an explanation of which evidence is missing.
#
# Safe on a 4 GB machine: one single-node cluster, one image build for one
# platform, and the cluster is deleted on exit, success or failure.
#
# Environment:
#   SMOKE_WAIT                   wait for rollout and first verdict (default 180s)
#   QUICKSTART_BUDGET_SECONDS    limit for the doc's commands (default 600)
#   LASTSEEN_IMAGE               image tag to build and load (default lastseen-operator:quickstart)
#   QUICKSTART_PLATFORM          image platform (default linux/amd64)
#   KIND_NODE_IMAGE              optional Kind node image override
#   KIND                         kind binary (default kind)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DOC="${ROOT}/docs/quickstart.md"
CLUSTER="lastseen-quickstart"
KIND="${KIND:-kind}"
IMAGE="${LASTSEEN_IMAGE:-lastseen-operator:quickstart}"
PLATFORM="${QUICKSTART_PLATFORM:-linux/amd64}"
NODE_IMAGE="${KIND_NODE_IMAGE:-}"
BUDGET="${QUICKSTART_BUDGET_SECONDS:-600}"
export SMOKE_WAIT="${SMOKE_WAIT:-180s}"
export LASTSEEN_IMAGE="${IMAGE}"

MARK_CONSUMERS="Consumers found for Secret db-creds-v1:"
MARK_REASONS="Why the verdict is Blocked"

log() { printf '\n==> %s\n' "$*"; }
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

for tool in docker "${KIND}" kubectl make go awk git; do
  command -v "${tool}" >/dev/null 2>&1 || die "required tool not found on PATH: ${tool}"
done
[[ -f "${DOC}" ]] || die "cannot find ${DOC}"

mkdir -p "${TMPDIR:-/tmp}"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/lastseen-quickstart.XXXXXX")"
# Throwaway kubeconfig: this script never touches your real one.
export KUBECONFIG="${WORK}/kubeconfig"
LOG="${WORK}/run.log"
RUN_SH="${WORK}/quickstart-run.sh"

KUSTOMIZATION="config/manager/kustomization.yaml"
KUSTOMIZATION_WAS_CLEAN=false
if git -C "${ROOT}" diff --quiet -- "${KUSTOMIZATION}" 2>/dev/null; then
  KUSTOMIZATION_WAS_CLEAN=true
fi

cleanup() {
  local rc=$?
  set +e
  if [[ ${rc} -ne 0 ]]; then
    log "Diagnostics (the run failed with exit code ${rc})"
    kubectl -n lastseen-system get pods 2>&1 | tail -n 10
    kubectl -n lastseen-system logs deployment/lastseen-controller-manager --tail=30 2>&1
    kubectl -n lastseen-demo get credentialrotations 2>&1 | tail -n 10
  fi
  log "Deleting kind cluster '${CLUSTER}'"
  "${KIND}" delete cluster --name "${CLUSTER}" --kubeconfig "${KUBECONFIG}" >/dev/null 2>&1
  # `make deploy` edits this file to set the image. Leave the working tree as it was.
  if [[ "${KUSTOMIZATION_WAS_CLEAN}" == true ]] && ! git -C "${ROOT}" diff --quiet -- "${KUSTOMIZATION}" 2>/dev/null; then
    git -C "${ROOT}" checkout --quiet -- "${KUSTOMIZATION}"
  fi
  rm -rf "${WORK}"
  exit "${rc}"
}
trap cleanup EXIT

# --- 1. Extract the commands from the doc -----------------------------------
log "Extracting quickstart-run blocks from docs/quickstart.md"
{
  printf '#!/usr/bin/env bash\nset -euo pipefail\ncd %q\n' "${ROOT}"
  awk '
    /^```bash quickstart-run[[:space:]]*$/ { inblk = 1; n++; printf "# --- quickstart block %d (docs/quickstart.md:%d)\n", n, NR; next }
    inblk && /^```[[:space:]]*$/ { inblk = 0; next }
    inblk { print }
    END {
      if (inblk) { print "unterminated quickstart-run block" > "/dev/stderr"; exit 4 }
      if (n == 0) { print "no quickstart-run blocks found" > "/dev/stderr"; exit 3 }
    }
  ' "${DOC}"
} >"${RUN_SH}" || die "could not extract quickstart-run blocks from ${DOC}"

BLOCKS="$(grep -c '^# --- quickstart block' "${RUN_SH}")"
log "Extracted ${BLOCKS} block(s)"

LAST_CMD="$(grep -Ev '^[[:space:]]*(#|$)' "${RUN_SH}" | tail -n 1)"
if ! [[ "${LAST_CMD}" =~ ^kubectl([[:space:]]+-n[[:space:]]+[a-z0-9-]+)?[[:space:]]+get[[:space:]]+credentialrotations?([[:space:]].*)?$ ]]; then
  die "the last quickstart command must be 'kubectl get credentialrotations' so the doc ends on the verdict; found: ${LAST_CMD}"
fi

# --- 2. Cluster and image (4 GB safe: one node, one platform) ---------------
log "Cleaning up any stale cluster named '${CLUSTER}'"
"${KIND}" delete cluster --name "${CLUSTER}" --kubeconfig "${KUBECONFIG}" >/dev/null 2>&1 || true

log "Creating single-node Kind cluster '${CLUSTER}'"
kind_args=(create cluster --name "${CLUSTER}" --kubeconfig "${KUBECONFIG}" --wait 120s)
if [[ -n "${NODE_IMAGE}" ]]; then
  kind_args+=(--image "${NODE_IMAGE}")
fi
"${KIND}" "${kind_args[@]}"

log "Building ${IMAGE} for ${PLATFORM}"
DOCKER_BUILDKIT=1 docker build --platform "${PLATFORM}" --provenance=false -t "${IMAGE}" "${ROOT}"

log "Loading ${IMAGE} into Kind"
"${KIND}" load docker-image "${IMAGE}" --name "${CLUSTER}"

# --- 3. Run exactly what the doc says ----------------------------------------
log "Running the quickstart commands (budget ${BUDGET}s)"
START=${SECONDS}
set +e
bash "${RUN_SH}" 2>&1 | tee "${LOG}"
RC=${PIPESTATUS[0]}
set -e
ELAPSED=$((SECONDS - START))

[[ ${RC} -eq 0 ]] || die "a quickstart command failed (exit code ${RC}); see the output above"
if [[ ${ELAPSED} -gt ${BUDGET} ]]; then
  die "the quickstart commands took ${ELAPSED}s; the doc promises under ${BUDGET}s"
fi

# --- 4. Assertions -----------------------------------------------------------
section() { # section <start-marker> <stop-regex>: non-blank lines between them
  awk -v start="$1" -v stop="$2" '
    index($0, start) { f = 1; next }
    f && $0 ~ stop { f = 0 }
    f && NF { print }
  ' "${LOG}"
}

log "Checking the result"

grep -qF "${MARK_CONSUMERS}" "${LOG}" || die "the doc no longer prints '${MARK_CONSUMERS}'; the doc and this test disagree"
grep -qF "${MARK_REASONS}" "${LOG}" || die "the doc no longer prints '${MARK_REASONS}'; the doc and this test disagree"

CONSUMERS="$(section "${MARK_CONSUMERS}" "${MARK_REASONS}")"
REASONS="$(section "${MARK_REASONS}" '^NAME')"

[[ -n "${CONSUMERS}" ]] || die "the explanation lists no consumers"
grep -Eqi 'cronjob|nightly' <<<"${CONSUMERS}" \
  || die "the consumer explanation does not mention the CronJob. Output was:
${CONSUMERS}"

[[ -n "${REASONS}" ]] || die "the explanation lists no reasons or missing evidence"
grep -Eqi 'evidence|usage|provider|unavailable' <<<"${REASONS}" \
  || die "the reasons do not say which evidence is missing. Output was:
${REASONS}"

# The visible verdict: the last table the doc prints (from its final NAME header
# to the end) must show Blocked. Prose such as the explanation headings does not count.
TABLE="$(awk '/^NAME/ { f = 1; t = "" } f { t = t $0 "\n" } END { printf "%s", t }' "${LOG}")"
[[ -n "${TABLE}" ]] || die "the doc does not end with a kubectl table"
grep -Eq '(^|[[:space:]])Blocked([[:space:]]|$)' <<<"${TABLE}" \
  || die "the doc does not end with a visible Blocked verdict. The final table was:
${TABLE}"

# Independent check of the live object, so the test does not trust the doc's output alone.
DECISION="$(kubectl -n lastseen-demo get credentialrotation quickstart -o jsonpath='{.status.gateVerdict.decision}')"
[[ "${DECISION}" == "Blocked" ]] || die "the live verdict is '${DECISION}', expected 'Blocked'"

# Zero-secret check: no secret value may appear in the doc output or in the
# operator's log.
MANAGER_LOG="${WORK}/manager.log"
kubectl -n lastseen-system logs deployment/lastseen-controller-manager >"${MANAGER_LOG}" 2>&1 || true
for ref in "lastseen-demo db-creds-v1" "lastseen-demo db-creds-v2" "lastseen-system lastseen-quickstart-audit"; do
  read -r ns name <<<"${ref}"
  value="$(kubectl -n "${ns}" get secret "${name}" -o jsonpath='{.data.password}' | base64 -d)"
  [[ -n "${value}" ]] || die "could not read the test secret ${ns}/${name}"
  if grep -qF -- "${value}" "${LOG}" "${MANAGER_LOG}"; then
    die "a secret value from ${ns}/${name} appears in the quickstart output or the operator log"
  fi
done

log "PASS: ${BLOCKS} blocks, ${ELAPSED}s (budget ${BUDGET}s), Blocked verdict with consumers and missing evidence explained, no secret values in output"
