#!/usr/bin/env bash
# In-cluster smoke test for Lastseen (advisory-only, docs/adr/001).
#
# Builds the manager image, deploys it with the real manifests into a throwaway
# single-node Kind cluster, runs a live PostgreSQL provider, performs one rotation
# and checks, from inside the cluster:
#   - the verdict is Blocked and the evidence came through the real Postgres path
#   - the manager ServiceAccount's RBAC (kubectl auth can-i matrix, no wildcards)
#   - R10: the manager wrote nothing to workloads or Secrets
#   - ADR-005: no generated credential appears in logs, status or Events
#
# Needs: docker, kind, kubectl, openssl, make. Network access for images.
# Run with: make kind-smoke
#
# Environment (all optional):
#   KIND_NODE_IMAGE  Kind node image (default kindest/node:v1.37.0)
#   SMOKE_WAIT       timeout for every wait (default 90s)
#   BASE_IMAGE       passed to docker build as --build-arg BASE_IMAGE=...
set -euo pipefail

CLUSTER="lastseen-smoke"
NS="lastseen-system"
APP_NS="payments"
IMG="lastseen-operator:smoke"
KIND_NODE_IMAGE="${KIND_NODE_IMAGE:-kindest/node:v1.37.0}"
PG_IMAGE="postgres:17-alpine"
WAIT="${SMOKE_WAIT:-90s}"
MANAGER="lastseen-controller-manager"
SA_USER="system:serviceaccount:${NS}:${MANAGER}"
PG_HOST="postgres.${NS}.svc.cluster.local"
PC_NAME="smoke-postgres"
CR_NAME="rotate-db-creds"
AUDIT_USER="svc_audit"
TARGET_IDENTITY="payments_app"
AUDIT_SECRET="audit-db-creds"
SUPER_SECRET="pg-superuser"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORKDIR=""
KUSTOMIZATION="${ROOT}/config/manager/kustomization.yaml"
KUSTOMIZATION_BACKUP=""
SECRETS=()
FAILS=0

log() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }
note_fail() { printf 'FAIL: %s\n' "$*" >&2; FAILS=$((FAILS + 1)); }

case "${1:-}" in
  -h|--help) sed -n '2,19p' "${BASH_SOURCE[0]}"; exit 0 ;;
  "") ;;
  *) die "unknown argument: $1" ;;
esac

# Replaces every generated credential in stdin with [REDACTED]. Pure bash: the
# values never appear in a process argument list and never touch the disk.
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
  echo "---- credentialrotations ----"
  kubectl get credentialrotations -A 2>&1 | scrub
  echo "---- providerconfigs ----"
  kubectl get providerconfigs -A -o wide 2>&1 | scrub
  kubectl describe providerconfigs 2>&1 | tail -n 40 | scrub
  echo "---- manager logs (last 200) ----"
  kubectl -n "$NS" logs "deployment/${MANAGER}" --tail=200 2>&1 | scrub
  echo "---- postgres logs (last 40) ----"
  kubectl -n "$NS" logs pod/postgres --tail=40 2>&1 | scrub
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
    echo "kind-smoke: PASS"
  else
    echo "kind-smoke: FAIL (exit ${rc})" >&2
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

# Secret helpers: values travel through process substitution and a pipe, never argv.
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

# ---- manager image and deployment -------------------------------------------
log "Building ${IMG}"
build_args=()
if [[ -n "${BASE_IMAGE:-}" ]]; then build_args=(--build-arg "BASE_IMAGE=${BASE_IMAGE}"); fi
docker build --platform linux/amd64 --provenance=false "${build_args[@]}" -t "$IMG" .
kind load docker-image "$IMG" --name "$CLUSTER"

# Pre-load the Postgres image so a slow registry cannot eat the wait budget.
docker pull --platform linux/amd64 -q "$PG_IMAGE" >/dev/null
docker save --platform linux/amd64 "$PG_IMAGE" | docker exec -i "${CLUSTER}-control-plane" ctr --namespace=k8s.io images import --digests --snapshotter=overlayfs - >/dev/null

log "Deploying the operator (make install deploy IMG=${IMG})"
KUSTOMIZATION_BACKUP="${WORKDIR}/manager-kustomization.bak"
cp "$KUSTOMIZATION" "$KUSTOMIZATION_BACKUP"   # 'make deploy' edits it; cleanup restores it
GOFLAGS="${GOFLAGS:--p=1}" make install deploy IMG="$IMG"
kubectl -n "$NS" rollout status "deployment/${MANAGER}" --timeout="$WAIT"
kubectl -n "$NS" wait --for=condition=Available "deployment/${MANAGER}" --timeout="$WAIT"

ns_env="$(kubectl -n "$NS" get "deployment/${MANAGER}" \
  -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="POD_NAMESPACE")].valueFrom.fieldRef.fieldPath}')"
[[ "$ns_env" == "metadata.namespace" ]] || die "POD_NAMESPACE is not set from the downward API."
kubectl -n "$NS" get serviceaccount "$MANAGER" >/dev/null || die "ServiceAccount ${MANAGER} not found."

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

# ---- workloads and the rotation ---------------------------------------------
log "Creating namespace ${APP_NS}, Secret db-creds and the consumers"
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
---
apiVersion: batch/v1
kind: CronJob
metadata:
  name: nightly-reconciler
  namespace: payments
spec:
  schedule: "0 3 * * *"
  suspend: true
  jobTemplate:
    spec:
      template:
        spec:
          restartPolicy: Never
          containers:
          - name: reconciler
            image: postgres:17-alpine
            imagePullPolicy: IfNotPresent
            command: ["sleep", "60"]
            env:
            - name: DB_PASSWORD_PREVIOUS
              valueFrom:
                secretKeyRef: {name: db-creds, key: DB_PASSWORD_PREVIOUS}
YAML
kubectl -n "$APP_NS" rollout status deployment/payments-api --timeout="$WAIT"

log "Rotating db-creds (apply sends a PATCH; the value never appears in argv)"
put_secret2 "$APP_NS" db-creds DB_PASSWORD_PREVIOUS "$DB_PREV_PW" DB_PASSWORD "$DB_NEW_PW"
DISTRIBUTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
sleep 2   # restarted pods must start strictly after distributedAt (second precision)
kubectl -n "$APP_NS" rollout restart deployment/payments-api
kubectl -n "$APP_NS" rollout status deployment/payments-api --timeout="$WAIT"
sleep 3   # let controllers settle before the baseline

snapshot() { # resourceVersion, generation and field managers; no values
  local ref
  for ref in deployment/payments-api cronjob/nightly-reconciler secret/db-creds; do
    printf '%s rv=%s gen=%s managers=%s\n' "$ref" \
      "$(kubectl -n "$APP_NS" get "$ref" -o jsonpath='{.metadata.resourceVersion}')" \
      "$(kubectl -n "$APP_NS" get "$ref" -o jsonpath='{.metadata.generation}')" \
      "$(kubectl -n "$APP_NS" get "$ref" --show-managed-fields \
          -o jsonpath='{range .metadata.managedFields[*]}{.manager}/{.operation};{end}')"
  done
}
log "R10 baseline (before the manager sees this rotation)"
BEFORE="$(snapshot)"
printf '%s\n' "$BEFORE"

# ---- ProviderConfig and CredentialRotation ----------------------------------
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

log "Creating the CredentialRotation (distributedAt=${DISTRIBUTED_AT})"
kubectl apply -f - <<YAML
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
kubectl wait --for=jsonpath='{.status.gateVerdict.decision}'=Blocked \
  "credentialrotation/${CR_NAME}" -n "$APP_NS" --timeout="$WAIT"

log "Advisory verdict assertions"
table="$(kubectl get credentialrotations -n "$APP_NS")"
printf '%s\n' "$table"
grep -Eq 'PHASE[[:space:]]+VERDICT' <<<"$table" || die "PHASE and VERDICT columns are missing."
grep -q 'Blocked' <<<"$table" || die "expected VERDICT=Blocked."
phase="$(kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" -o jsonpath='{.status.phase}')"
case "$phase" in
  Distributed|Observing) echo "phase=${phase} (unrolled CronJob keeps rolledAt unset; either is valid)" ;;
  *) die "unexpected phase '${phase}', expected Distributed or Observing." ;;
esac
echo "reason codes: $(kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" \
  -o jsonpath='{range .status.gateVerdict.reasons[*]}{.code} {end}')"
summary="$(kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" \
  -o jsonpath='{range .status.evidenceSummary.items[*]}{@}{"\n"}{end}')"
if grep -Eq 'Provider sampling failed|ProviderConfig' <<<"$summary"; then
  die "provider sampling failed or the ProviderConfig was rejected; the live Postgres path did not work."
fi

# ---- force extra reconciles, then the R10 audit -----------------------------
log "R10: forcing two more reconciles, then comparing workloads and Secrets"
for n in 1 2; do
  before_eval="$(kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" \
    -o jsonpath='{.status.gateVerdict.evaluatedAt}')"
  kubectl -n "$APP_NS" annotate "credentialrotation/${CR_NAME}" "smoke.lastseen/poke=${n}" --overwrite >/dev/null
  deadline=$((SECONDS + 90))
  cur="$before_eval"
  while (( SECONDS < deadline )); do
    cur="$(kubectl -n "$APP_NS" get "credentialrotation/${CR_NAME}" \
      -o jsonpath='{.status.gateVerdict.evaluatedAt}')"
    [[ -n "$cur" && "$cur" != "$before_eval" ]] && break
    sleep 2
  done
  [[ "$cur" != "$before_eval" ]] || die "no new evaluation after poke ${n}."
done
AFTER="$(snapshot)"
if [[ "$BEFORE" != "$AFTER" ]]; then
  diff <(printf '%s\n' "$BEFORE") <(printf '%s\n' "$AFTER") || true
  die "R10 violated: a workload or Secret changed while the manager reconciled."
fi
echo "R10 ok: resourceVersion, generation and field managers are identical."

# ---- RBAC matrix ------------------------------------------------------------
log "RBAC matrix as ${SA_USER}"
can() { # expected verb resource [-n ns | --subresource=x ...]
  local want="$1"; shift
  local got
  got="$(kubectl auth can-i "$@" --as="$SA_USER" 2>/dev/null || true)"
  got="${got%%$'\n'*}"
  if [[ "$got" == "$want" ]]; then
    printf '  ok   %-3s  can-i %s\n' "$want" "$*"
  else
    note_fail "can-i $* : expected '${want}', got '${got}'"
  fi
}

# Required by the task
can yes get    secrets -n "$NS"
can no  get    secrets -n "$APP_NS"
can no  list   secrets -n "$NS"
can no  delete secrets -n "$NS"
can no  patch  deployments.apps -n "$APP_NS"
can no  delete deployments.apps -n "$APP_NS"
can no  '*' '*'

# R10: no write verb on anything the operator only reads
for res in secrets deployments.apps statefulsets.apps daemonsets.apps cronjobs.batch jobs.batch pods; do
  for verb in create update patch delete deletecollection; do
    can no "$verb" "$res" -n "$APP_NS"
  done
done
for verb in create update patch delete watch; do
  can no "$verb" secrets -n "$NS"
done
can no get secrets -n kube-system

# Positive controls: they catch a typo or a missing rule in this script
can yes get   pods -n "$APP_NS"
can yes list  deployments.apps -n "$APP_NS"
can yes list  cronjobs.batch -n "$APP_NS"
can yes patch credentialrotations.security.lastseen-operator.github.io --subresource=status -n "$APP_NS"
can yes patch providerconfigs.security.lastseen-operator.github.io --subresource=status

log "Live Role and ClusterRole: no wildcards, no secrets in the ClusterRole"
wild='^[[:space:]]*-[[:space:]]*.?\*.?[[:space:]]*$'
cr_yaml="$(kubectl get clusterrole lastseen-manager-role -o yaml 2>/dev/null)" \
  || die "ClusterRole lastseen-manager-role not found."
role_yaml="$(kubectl -n "$NS" get role lastseen-manager-role -o yaml 2>/dev/null)" \
  || die "Role lastseen-manager-role not found in ${NS}."
grep -Eq "$wild" <<<"$cr_yaml"   && note_fail "wildcard rule in ClusterRole lastseen-manager-role"
grep -Eq "$wild" <<<"$role_yaml" && note_fail "wildcard rule in Role lastseen-manager-role"
grep -Eq '^[[:space:]]*-[[:space:]]*.?secrets.?[[:space:]]*$' <<<"$cr_yaml" \
  && note_fail "the ClusterRole grants secrets (it must not, docs/adr/001)"
if (( FAILS > 0 )); then die "${FAILS} RBAC assertion(s) failed."; fi
echo "RBAC ok."

# ---- ADR-005: no credential anywhere the manager can write ------------------
log "Zero-secret assertions over logs, status and Events"
logs="$(kubectl -n "$NS" logs "deployment/${MANAGER}" --tail=-1 2>&1)"
cr_json="$(kubectl -n "$APP_NS" get credentialrotation -o json)"
pc_json="$(kubectl get providerconfigs -o json)"
ev_json="$(kubectl get events -A -o json)"

grep -q 'evaluated' <<<"$logs" || die "manager logs hold no 'evaluated' line; the leak check would prove nothing."

check_clean() { # label content
  local s
  for s in "${SECRETS[@]}"; do
    if [[ "$2" == *"$s"* ]]; then
      note_fail "a generated credential appears in: $1"
    fi
  done
}
check_clean "manager logs" "$logs"
check_clean "CredentialRotation status" "$cr_json"
check_clean "ProviderConfig status" "$pc_json"
check_clean "Events" "$ev_json"
if (( FAILS > 0 )); then die "credential leak detected (values not printed)."; fi
echo "No generated credential appears in manager logs, CredentialRotation, ProviderConfig or Events."

log "All assertions passed"
