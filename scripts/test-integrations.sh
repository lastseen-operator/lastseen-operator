#!/usr/bin/env bash
# Ecosystem integration test for Lastseen (advisory-only, docs/adr/001).
#
# Deploys the manager in-cluster into a throwaway single-node Kind cluster with a
# live PostgreSQL provider and checks two integration behaviours:
#
#   1. External Secrets Operator (ESO) producer interplay. A minimal stand-in
#      ExternalSecret CRD is installed (the real ESO is NOT installed). An
#      ExternalSecret whose spec.target.name is db-creds must make the rotation
#      report Stalled=True/ExternallyManaged and a Blocked verdict with reason
#      ExternallyManaged (code LS-EXTERNALLY-MANAGED). Removing the ExternalSecret
#      must lift the block and return the rotation to Observing.
#      Note: Lastseen detects the producer from ExternalSecret objects
#      (spec.target.name, else metadata.name), not from ownerReferences.
#
#   2. GitOps Server-Side Apply zero-drift. The CredentialRotation is applied with
#      --server-side --field-manager=argocd-application-controller (what Argo CD
#      does). A Reloader-style annotation rollout is simulated on Deployment/
#      payments-api by hand (the real Reloader is NOT installed). The test then
#      checks that metadata.generation did not move, status.observedGeneration
#      equals it, .spec is unchanged, and no manager other than the GitOps field
#      manager owns any .spec field.
#
# Not exercised here: the real External Secrets Operator, Stakater Reloader,
# Argo CD, Flux and HashiCorp Vault controllers. See docs/integrations/.
#
# Needs: docker, kind, kubectl, openssl, make. Network access for images.
# Run with: make test-integrations-kind
#
# Environment (all optional):
#   KIND_NODE_IMAGE  Kind node image (default kindest/node:v1.37.0)
#   SMOKE_WAIT       timeout for every wait, whole seconds with an s suffix (default 90s)
#   BASE_IMAGE       passed to docker build as --build-arg BASE_IMAGE=...
set -euo pipefail

CLUSTER="lastseen-integrations"
NS="lastseen-system"
APP_NS="payments"
IMG="lastseen-operator:integrations"
KIND_NODE_IMAGE="${KIND_NODE_IMAGE:-kindest/node:v1.37.0}"
PG_IMAGE="postgres:17-alpine"
WAIT="${SMOKE_WAIT:-90s}"
MANAGER="lastseen-controller-manager"
PG_HOST="postgres.${NS}.svc.cluster.local"
PC_NAME="integrations-postgres"
CR_NAME="rotate-db-creds"
AUDIT_USER="svc_audit"
TARGET_IDENTITY="payments_app"
AUDIT_SECRET="audit-db-creds"
SUPER_SECRET="pg-superuser"
GITOPS_MANAGER="argocd-application-controller"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORKDIR=""
KUSTOMIZATION="${ROOT}/config/manager/kustomization.yaml"
KUSTOMIZATION_BACKUP=""
SECRETS=()

log() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

case "${1:-}" in
  -h|--help) sed -n '2,32p' "${BASH_SOURCE[0]}"; exit 0 ;;
  "") ;;
  *) die "unknown argument: $1" ;;
esac

[[ "$WAIT" =~ ^[0-9]+s$ ]] || die "SMOKE_WAIT must be whole seconds with an s suffix, for example 180s (got '${WAIT}')."
WAIT_SECS="${WAIT%s}"

# Replaces every generated credential in stdin with [REDACTED]. Pure bash.
scrub() {
  local line s
  while IFS= read -r line || [[ -n "$line" ]]; do
    for s in "${SECRETS[@]}"; do
      if [[ -n "$s" ]]; then line="${line//"$s"/[REDACTED]}"; fi
    done
    printf '%s\n' "$line"
  done
}

diagnostics() {
  [[ -n "${KUBECONFIG:-}" && -f "${KUBECONFIG}" ]] || return 0
  echo
  echo "==== diagnostics (generated credentials are scrubbed) ===="
  kubectl get pods -A -o wide 2>&1 | scrub
  echo "---- events (last 60) ----"
  kubectl get events -A --sort-by=.lastTimestamp 2>&1 | tail -n 60 | scrub
  echo "---- credentialrotations (status) ----"
  kubectl -n "$APP_NS" get credentialrotations -o yaml 2>&1 | scrub
  echo "---- providerconfigs ----"
  kubectl get providerconfigs -o wide 2>&1 | scrub
  echo "---- externalsecrets (stand-in CRD) ----"
  kubectl -n "$APP_NS" get externalsecrets.external-secrets.io 2>&1 | scrub
  echo "---- manager logs (last 200) ----"
  kubectl -n "$NS" logs "deployment/${MANAGER}" --tail=200 2>&1 | scrub
}

cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  if [[ $rc -ne 0 ]]; then
    diagnostics
  fi
  if [[ -n "$KUSTOMIZATION_BACKUP" && -f "$KUSTOMIZATION_BACKUP" ]]; then
    if ! cmp -s "$KUSTOMIZATION_BACKUP" "$KUSTOMIZATION"; then
      cp "$KUSTOMIZATION_BACKUP" "$KUSTOMIZATION"
      echo "Restored config/manager/kustomization.yaml"
    fi
  fi
  if [[ -n "$WORKDIR" ]]; then
    rm -rf "$WORKDIR"
  fi
  if command -v kind >/dev/null 2>&1; then
    log "Deleting kind cluster '${CLUSTER}'"
    kind delete cluster --name "$CLUSTER"
  fi
  if [[ $rc -eq 0 ]]; then
    echo "test-integrations: PASS"
  else
    echo "test-integrations: FAIL (exit ${rc})" >&2
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# ---- prerequisites ----------------------------------------------------------
for c in docker kind kubectl openssl make; do
  command -v "$c" >/dev/null 2>&1 || die "$c is not installed."
done
docker info >/dev/null 2>&1 || die "Docker is not running or not reachable."

cd "$ROOT"
[[ -f "$KUSTOMIZATION" ]] || die "config/manager/kustomization.yaml not found."

WORKDIR="$(mktemp -d)"
chmod 700 "$WORKDIR"
export KUBECONFIG="${WORKDIR}/kubeconfig"   # never touch the user's kubeconfig

# ---- throwaway credentials (ADR-005): generated now, never printed ----------
gen() { openssl rand -hex 16; }
AUDIT_PW="$(gen)"
PG_SUPER_PW="$(gen)"
DB_PREV_PW="$(gen)"
DB_NEW_PW="$(gen)"
SECRETS=("$AUDIT_PW" "$PG_SUPER_PW" "$DB_PREV_PW" "$DB_NEW_PW")

put_secret1() { # namespace name key value
  kubectl -n "$1" create secret generic "$2" \
    --from-file="$3"=<(printf '%s' "$4") \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}
put_secret2() { # namespace name key1 value1 key2 value2
  kubectl -n "$1" create secret generic "$2" \
    --from-file="$3"=<(printf '%s' "$4") \
    --from-file="$5"=<(printf '%s' "$6") \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

# ---- helpers ----------------------------------------------------------------
cr_get() { # jsonpath expression
  kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" -o "jsonpath=$1" 2>/dev/null || true
}

# await_eq DESCRIPTION JSONPATH EXPECTED: polls until the value equals EXPECTED.
await_eq() {
  local desc="$1" path="$2" want="$3" got="" deadline=$((SECONDS + WAIT_SECS))
  while (( SECONDS < deadline )); do
    got="$(cr_get "$path")"
    if [[ "$got" == "$want" ]]; then
      printf '  ok   %s (%s)\n' "$desc" "$got"
      return 0
    fi
    sleep 3
  done
  die "${desc}: expected '${want}', last saw '${got}' after ${WAIT}."
}

# await_contains DESCRIPTION JSONPATH WORD: polls until the value contains WORD.
await_contains() {
  local desc="$1" path="$2" word="$3" got="" deadline=$((SECONDS + WAIT_SECS))
  while (( SECONDS < deadline )); do
    got="$(cr_get "$path")"
    if [[ " ${got} " == *" ${word} "* ]]; then
      printf '  ok   %s (%s)\n' "$desc" "$got"
      return 0
    fi
    sleep 3
  done
  die "${desc}: expected '${word}' in '${got}' after ${WAIT}."
}

# await_absent DESCRIPTION JSONPATH WORD: polls until the value no longer contains WORD.
await_absent() {
  local desc="$1" path="$2" word="$3" got="" deadline=$((SECONDS + WAIT_SECS))
  while (( SECONDS < deadline )); do
    got="$(cr_get "$path")"
    if [[ " ${got} " != *" ${word} "* ]]; then
      printf '  ok   %s (now: %s)\n' "$desc" "${got:-none}"
      return 0
    fi
    sleep 3
  done
  die "${desc}: '${word}' is still present in '${got}' after ${WAIT}."
}

# await_new_evaluation PREVIOUS: waits for status.gateVerdict.evaluatedAt to move.
await_new_evaluation() {
  local before="$1" cur="" deadline=$((SECONDS + WAIT_SECS))
  while (( SECONDS < deadline )); do
    cur="$(cr_get '{.status.gateVerdict.evaluatedAt}')"
    [[ -n "$cur" && "$cur" != "$before" ]] && return 0
    sleep 3
  done
  die "the manager did not evaluate the rotation again within ${WAIT}."
}

reason_codes() { cr_get '{range .status.gateVerdict.reasons[*]}{.code} {end}'; }

# ---- cluster ----------------------------------------------------------------
log "Creating single-node kind cluster '${CLUSTER}' (${KIND_NODE_IMAGE})"
if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  echo "A leftover cluster named '${CLUSTER}' exists; deleting it first."
  kind delete cluster --name "$CLUSTER"
fi
kind create cluster --name "$CLUSTER" --image "$KIND_NODE_IMAGE" \
  --kubeconfig "$KUBECONFIG" --wait 90s
nodes="$(kubectl get nodes --no-headers | wc -l | tr -d ' ')"
[[ "$nodes" == "1" ]] || die "expected a single-node cluster, found ${nodes} nodes."

# The stand-in ExternalSecret CRD is installed BEFORE the manager starts, so the
# manager's REST mapper sees the API from its first reconcile. It accepts any
# fields. It is NOT the External Secrets Operator CRD and has no controller.
log "Installing a stand-in ExternalSecret CRD (external-secrets.io/v1, no controller)"
kubectl apply -f - <<'YAML'
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: externalsecrets.external-secrets.io
spec:
  group: external-secrets.io
  scope: Namespaced
  names:
    kind: ExternalSecret
    listKind: ExternalSecretList
    plural: externalsecrets
    singular: externalsecret
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
YAML
kubectl wait --for=condition=Established crd/externalsecrets.external-secrets.io --timeout="$WAIT"

# ---- manager image and deployment -------------------------------------------
log "Building ${IMG}"
build_args=()
if [[ -n "${BASE_IMAGE:-}" ]]; then build_args=(--build-arg "BASE_IMAGE=${BASE_IMAGE}"); fi
docker build --platform linux/amd64 --provenance=false "${build_args[@]}" -t "$IMG" .
kind load docker-image "$IMG" --name "$CLUSTER"

docker pull --platform linux/amd64 -q "$PG_IMAGE" >/dev/null
docker save --platform linux/amd64 "$PG_IMAGE" | docker exec -i "${CLUSTER}-control-plane" ctr --namespace=k8s.io images import --digests --snapshotter=overlayfs - >/dev/null

log "Deploying the operator (make install deploy IMG=${IMG})"
KUSTOMIZATION_BACKUP="${WORKDIR}/manager-kustomization.bak"
cp "$KUSTOMIZATION" "$KUSTOMIZATION_BACKUP"   # 'make deploy' edits it; cleanup restores it
GOFLAGS="${GOFLAGS:--p=1}" make install deploy IMG="$IMG"
kubectl -n "$NS" rollout status "deployment/${MANAGER}" --timeout="$WAIT"
kubectl -n "$NS" wait --for=condition=Available "deployment/${MANAGER}" --timeout="$WAIT"

# ---- live PostgreSQL (TLS on, audit role with pg_read_all_stats) ------------
log "Deploying PostgreSQL (${PG_IMAGE}) with ssl=on"
put_secret1 "$NS" "$SUPER_SECRET" password "$PG_SUPER_PW"
put_secret2 "$NS" "$AUDIT_SECRET" username "$AUDIT_USER" password "$AUDIT_PW"

kubectl apply -f - <<'YAML'
apiVersion: v1
kind: ConfigMap
metadata:
  name: postgres-init
  namespace: lastseen-system
data:
  10-audit-role.sh: |
    #!/bin/sh
    set -eu
    psql -v ON_ERROR_STOP=1 -v audit_user="$AUDIT_USER" -v audit_pw="$AUDIT_PASSWORD" \
      --username "${POSTGRES_USER:-postgres}" --dbname postgres <<'SQL'
    CREATE ROLE :"audit_user" LOGIN PASSWORD :'audit_pw';
    GRANT pg_read_all_stats TO :"audit_user";
    SQL
---
apiVersion: v1
kind: Pod
metadata:
  name: postgres
  namespace: lastseen-system
  labels:
    app: postgres
spec:
  terminationGracePeriodSeconds: 5
  containers:
  - name: postgres
    image: postgres:17-alpine
    imagePullPolicy: IfNotPresent
    command: ["/bin/sh", "-c"]
    args:
    - |
      set -eu
      command -v openssl >/dev/null 2>&1 || apk add --no-cache openssl >/dev/null
      mkdir -p /tmp/tls
      openssl req -new -x509 -days 1 -nodes \
        -subj "/CN=postgres.lastseen-system.svc.cluster.local" \
        -out /tmp/tls/server.crt -keyout /tmp/tls/server.key >/dev/null 2>&1
      chown postgres:postgres /tmp/tls/server.crt /tmp/tls/server.key
      chmod 600 /tmp/tls/server.key
      exec docker-entrypoint.sh postgres -c ssl=on \
        -c ssl_cert_file=/tmp/tls/server.crt -c ssl_key_file=/tmp/tls/server.key
    env:
    - name: POSTGRES_PASSWORD
      valueFrom:
        secretKeyRef: {name: pg-superuser, key: password}
    - name: AUDIT_USER
      valueFrom:
        secretKeyRef: {name: audit-db-creds, key: username}
    - name: AUDIT_PASSWORD
      valueFrom:
        secretKeyRef: {name: audit-db-creds, key: password}
    ports:
    - containerPort: 5432
    readinessProbe:
      exec:
        command: ["pg_isready", "-h", "127.0.0.1", "-U", "postgres"]
      periodSeconds: 3
    resources:
      requests: {cpu: 50m, memory: 64Mi}
      limits: {memory: 256Mi}
    volumeMounts:
    - name: init
      mountPath: /docker-entrypoint-initdb.d
  volumes:
  - name: init
    configMap:
      name: postgres-init
      defaultMode: 0555
---
apiVersion: v1
kind: Service
metadata:
  name: postgres
  namespace: lastseen-system
spec:
  selector:
    app: postgres
  ports:
  - port: 5432
    targetPort: 5432
YAML
kubectl -n "$NS" wait --for=condition=Ready pod/postgres --timeout="$WAIT"

# ---- workload and the rotation ----------------------------------------------
log "Creating namespace ${APP_NS}, Secret db-creds and Deployment/payments-api"
kubectl create namespace "$APP_NS" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
put_secret2 "$APP_NS" db-creds DB_PASSWORD_PREVIOUS "$DB_PREV_PW" DB_PASSWORD "$DB_PREV_PW"

kubectl apply -f - <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: payments-api
  namespace: payments
spec:
  replicas: 1
  selector:
    matchLabels: {app: payments-api}
  template:
    metadata:
      labels: {app: payments-api}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
      - name: api
        image: postgres:17-alpine
        imagePullPolicy: IfNotPresent
        command: ["sleep", "3600"]
        env:
        - name: DB_PASSWORD
          valueFrom:
            secretKeyRef: {name: db-creds, key: DB_PASSWORD}
        resources:
          requests: {cpu: 10m, memory: 16Mi}
YAML
kubectl -n "$APP_NS" rollout status deployment/payments-api --timeout="$WAIT"

log "Rotating db-creds (apply sends a PATCH; the value never appears in argv)"
put_secret2 "$APP_NS" db-creds DB_PASSWORD_PREVIOUS "$DB_PREV_PW" DB_PASSWORD "$DB_NEW_PW"
DISTRIBUTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
sleep 2   # restarted pods must start strictly after distributedAt (second precision)
kubectl -n "$APP_NS" rollout restart deployment/payments-api
kubectl -n "$APP_NS" rollout status deployment/payments-api --timeout="$WAIT"
sleep 3

log "Creating the ProviderConfig and waiting for Ready"
kubectl apply -f - <<YAML
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: ProviderConfig
metadata:
  name: ${PC_NAME}
spec:
  type: postgresql
  postgresql:
    host: ${PG_HOST}
    port: 5432
    database: postgres
    sslMode: require
  adminSecretRef:
    name: ${AUDIT_SECRET}
    usernameKey: username
    passwordKey: password
  allowedNamespaces: ["${APP_NS}"]
YAML
kubectl wait --for=condition=Ready "providerconfig/${PC_NAME}" --timeout="$WAIT"

# ---- Test 1: ESO producer interplay -----------------------------------------
log "Test 1: an ExternalSecret that targets db-creds exists before the rotation starts"
kubectl apply -f - <<'YAML'
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: db-creds
  namespace: payments
spec:
  refreshInterval: 1h
  target:
    name: db-creds
YAML

CR_MANIFEST="${WORKDIR}/credentialrotation.yaml"
cat >"$CR_MANIFEST" <<YAML
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: ${CR_NAME}
  namespace: ${APP_NS}
spec:
  targetSecretRef:
    name: db-creds
  keyMapping:
    oldKeyField: DB_PASSWORD_PREVIOUS
    newKeyField: DB_PASSWORD
  providerRef:
    name: ${PC_NAME}
  target:
    identity: ${TARGET_IDENTITY}
  revocationPolicy:
    minObservationWindow: 10m
  distributedAt: "${DISTRIBUTED_AT}"
YAML

log "Applying the CredentialRotation with server-side apply as '${GITOPS_MANAGER}' (what Argo CD does)"
kubectl apply --server-side --field-manager="$GITOPS_MANAGER" -f "$CR_MANIFEST"

log "Test 1a: the ExternalSecret must stall the rotation"
await_eq "Stalled condition status" '{.status.conditions[?(@.type=="Stalled")].status}' "True"
await_eq "Stalled condition reason" '{.status.conditions[?(@.type=="Stalled")].reason}' "ExternallyManaged"
await_eq "SecretExternallyManaged condition" '{.status.conditions[?(@.type=="SecretExternallyManaged")].status}' "True"
await_eq "verdict decision" '{.status.gateVerdict.decision}' "Blocked"
await_contains "reason code ExternallyManaged" '{range .status.gateVerdict.reasons[*]}{.code} {end}' "ExternallyManaged"
echo "  reasons: $(reason_codes)"

log "Test 1b: removing the ExternalSecret must lift the block"
kubectl -n "$APP_NS" delete externalsecret.external-secrets.io db-creds
await_eq "Stalled condition status" '{.status.conditions[?(@.type=="Stalled")].status}' "False"
await_eq "Stalled condition reason" '{.status.conditions[?(@.type=="Stalled")].reason}' "NotStalled"
await_eq "SecretExternallyManaged condition" '{.status.conditions[?(@.type=="SecretExternallyManaged")].status}' "False"
await_absent "reason code ExternallyManaged" '{range .status.gateVerdict.reasons[*]}{.code} {end}' "ExternallyManaged"
await_eq "Reconciling reason" '{.status.conditions[?(@.type=="Reconciling")].reason}' "Observing"
await_eq "phase" '{.status.phase}' "Observing"
echo "  reasons now: $(reason_codes)"
echo "  (the 10m observation window has not elapsed, so Blocked/WindowNotElapsed is expected)"

# ---- Test 2: Reloader-style rollout and GitOps SSA zero-drift ---------------
log "Test 2: simulate a Reloader-style annotation rollout on Deployment/payments-api"
SPEC_BEFORE="$(cr_get '{.spec}')"
GEN_BEFORE="$(cr_get '{.metadata.generation}')"
[[ -n "$SPEC_BEFORE" && -n "$GEN_BEFORE" ]] || die "could not read the CredentialRotation spec and generation."
ROLLED_BEFORE="$(cr_get '{.status.rolledAt}')"
[[ -n "$ROLLED_BEFORE" ]] || die "status.rolledAt is empty before the simulated rollout."

# A hand-made stand-in for Stakater Reloader: a pod template annotation changes
# and the Deployment rolls. The real Reloader is not installed.
kubectl -n "$APP_NS" patch deployment/payments-api --field-manager=reloader-simulation --type=merge \
  -p '{"spec":{"template":{"metadata":{"annotations":{"reloader.stakater.com/last-reloaded-from":"simulated"}}}}}'
kubectl -n "$APP_NS" rollout status deployment/payments-api --timeout="$WAIT"

log "Test 2: the GitOps controller re-applies the same manifest (a resync)"
BEFORE_EVAL="$(cr_get '{.status.gateVerdict.evaluatedAt}')"
kubectl apply --server-side --field-manager="$GITOPS_MANAGER" -f "$CR_MANIFEST"
await_new_evaluation "$BEFORE_EVAL"
await_new_evaluation "$(cr_get '{.status.gateVerdict.evaluatedAt}')"

GEN_AFTER="$(cr_get '{.metadata.generation}')"
OBS_AFTER="$(cr_get '{.status.observedGeneration}')"
SPEC_AFTER="$(cr_get '{.spec}')"
[[ "$GEN_BEFORE" == "$GEN_AFTER" ]] || die "metadata.generation moved from ${GEN_BEFORE} to ${GEN_AFTER}."
[[ "$OBS_AFTER" == "$GEN_AFTER" ]] || die "status.observedGeneration=${OBS_AFTER} but metadata.generation=${GEN_AFTER}."
[[ "$SPEC_BEFORE" == "$SPEC_AFTER" ]] || die ".spec changed while only the GitOps controller and the manager touched the object."
echo "  ok   generation=${GEN_AFTER}, observedGeneration=${OBS_AFTER}, .spec unchanged"

other_fields="$(kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" --show-managed-fields \
  -o "jsonpath={range .metadata.managedFields[?(@.manager!=\"${GITOPS_MANAGER}\")]}{.manager}{\" \"}{.operation}{\" \"}{.subresource}{\" \"}{.fieldsV1}{\"\\n\"}{end}")"
echo "  field managers other than ${GITOPS_MANAGER}:"
sed -e 's/{.*//' <<<"$other_fields" | sed -e 's/^/    /'
if grep -q '"f:spec"' <<<"$other_fields"; then
  die "a field manager other than ${GITOPS_MANAGER} owns .spec fields."
fi
if grep -Eq '"f:(annotations|labels|finalizers|ownerReferences)"' <<<"$other_fields"; then
  die "a field manager other than ${GITOPS_MANAGER} owns metadata fields (annotations, labels, finalizers or ownerReferences)."
fi
echo "  ok   the manager owns only status; ${GITOPS_MANAGER} owns the spec"

ROLLED_AFTER="$(cr_get '{.status.rolledAt}')"
[[ -n "$ROLLED_AFTER" ]] || die "status.rolledAt vanished after the simulated rollout."
echo "  ok   status.rolledAt is still set (${ROLLED_AFTER}); the rollout did not reset the window"
echo "  verdict: $(cr_get '{.status.gateVerdict.decision}') reasons: $(reason_codes)"

log "All integration assertions passed"
