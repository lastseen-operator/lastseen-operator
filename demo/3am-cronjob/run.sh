#!/usr/bin/env bash
# Reproducible "3am CronJob" demo for Lastseen (advisory-only: nothing is revoked).
#
# Story: db-creds-v1 is being retired. The API already moved to db-creds-v2, but
# a nightly CronJob still references v1. Lastseen scan reports the leftover
# consumer (exit 2) before anything is revoked, then reports none (exit 0) after
# the CronJob is migrated.
set -euo pipefail

CLUSTER="lastseen-demo"
NAMESPACE="lastseen-demo"
USE_CURRENT_CONTEXT=false
KEEP=false
CREATED_CLUSTER=false

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
DEMO_DIR="${ROOT}/demo/3am-cronjob"
CLI="${ROOT}/bin/kubectl-lastseen"

log() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'USAGE'
Usage: demo/3am-cronjob/run.sh [--use-current-context] [--keep]

  --use-current-context  Do not create or delete a kind cluster; use the active
                         kubectl context. The 'lastseen-demo' namespace is left
                         in place afterwards (delete it with:
                         kubectl delete namespace lastseen-demo).
  --keep                 Keep the kind cluster 'lastseen-demo' after the run.
  -h, --help             Show this help.
USAGE
}

for arg in "$@"; do
  case "$arg" in
    --use-current-context) USE_CURRENT_CONTEXT=true ;;
    --keep) KEEP=true ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "unknown flag: ${arg}" ;;
  esac
done

cleanup() {
  local rc=$?
  if [[ "$CREATED_CLUSTER" == true && "$KEEP" == false ]]; then
    log "Deleting kind cluster '${CLUSTER}'"
    kind delete cluster --name "$CLUSTER" || true
  elif [[ "$CREATED_CLUSTER" == true ]]; then
    log "Keeping kind cluster '${CLUSTER}' (remove with: make demo-clean)"
  fi
  exit "$rc"
}
trap cleanup EXIT

# Runtime-generated ephemeral value. It is never printed, logged, or written to disk.
random_token() {
  local t
  t="$(head -c 48 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')"
  printf '%s' "${t:0:24}"
}

create_secret() {
  local name="$1" value
  value="$(random_token)"
  kubectl -n "$NAMESPACE" create secret generic "$name" \
    --from-file=password=<(printf '%s' "$value") \
    --dry-run=client -o yaml | kubectl apply -f -
}

SCAN_RC=0
run_scan() {
  local out
  SCAN_RC=0
  out="$("$CLI" scan -n "$NAMESPACE" --secret db-creds-v1 --check-keys)" || SCAN_RC=$?
  printf '%s\n' "$out"
}

command -v kubectl >/dev/null 2>&1 || die "kubectl is not installed."
if [[ "$USE_CURRENT_CONTEXT" == false ]]; then
  command -v kind >/dev/null 2>&1 || die "kind is not installed (or pass --use-current-context)."
fi

cd "$ROOT"

if [[ ! -x "$CLI" ]]; then
  log "Building ${CLI} (make build-cli)"
  make build-cli
  [[ -x "$CLI" ]] || die "make build-cli did not produce ${CLI}. Check the build-cli target."
fi

if [[ "$USE_CURRENT_CONTEXT" == true ]]; then
  log "Using current kubectl context: $(kubectl config current-context)"
else
  existing="$(kind get clusters 2>/dev/null || true)"
  if grep -qx "$CLUSTER" <<<"$existing"; then
    die "kind cluster '${CLUSTER}' already exists. Run 'make demo-clean' first, or use --use-current-context."
  fi
  log "Creating kind cluster '${CLUSTER}'"
  kind create cluster --name "$CLUSTER" --wait 120s
  CREATED_CLUSTER=true
  kubectl config use-context "kind-${CLUSTER}" >/dev/null
fi

log "Applying namespace and creating ephemeral Secrets (values are never printed)"
kubectl apply -f "${DEMO_DIR}/namespace.yaml"
create_secret db-creds-v1
create_secret db-creds-v2

log "Applying workloads (Deployment at replicas: 0, CronJob suspended)"
kubectl apply -f "${DEMO_DIR}/deployment-api.yaml"
kubectl apply -f "${DEMO_DIR}/cronjob-nightly.yaml"

log "Step A: pre-migration scan (expect exit 2: nightly-reconciler still references db-creds-v1)"
run_scan
echo "exit code: ${SCAN_RC}"
[[ "$SCAN_RC" -eq 2 ]] || die "Step A expected exit code 2, got ${SCAN_RC}."

log "Step B: migrate nightly-reconciler to db-creds-v2"
kubectl apply -f "${DEMO_DIR}/cronjob-nightly-migrated.yaml"

log "Step C: post-migration scan (expect exit 0: no references found)"
run_scan
echo "exit code: ${SCAN_RC}"
[[ "$SCAN_RC" -eq 0 ]] || die "Step C expected exit code 0, got ${SCAN_RC}."

log "Demo complete."
echo "Note: exit 0 means Lastseen found no remaining references in the scanned scope."
echo "It does not prove that revoking db-creds-v1 will cause no harm. Lastseen is advisory-only"
echo "and never revokes or alters credentials. See docs/THREAT_MODEL.md for limits."
