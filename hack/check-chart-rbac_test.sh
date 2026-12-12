#!/usr/bin/env bash
# Single-fault negative tests for check-chart-rbac.sh, starting from a valid baseline.
set -euo pipefail

check="$(dirname "$0")/check-chart-rbac.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

cat >"${tmp}/base.yaml" <<'YAML'
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: c
rules:
- apiGroups:
  - ""
  resources:
  - pods
  verbs:
  - get
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: s
  namespace: ns1
rules:
- apiGroups:
  - ""
  resources:
  - secrets
  verbs:
  - get
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: b
  namespace: ns1
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: s
YAML

"${check}" "${tmp}/base.yaml" ns1 >/dev/null || { echo "baseline rejected" >&2; exit 1; }

# $1 = sed program that injects one fault, $2 = expected message
reject() {
  sed "$1" "${tmp}/base.yaml" >"${tmp}/case.yaml"
  if out="$("${check}" "${tmp}/case.yaml" ns1 2>&1)"; then
    echo "accepted a faulty manifest: $2" >&2
    exit 1
  fi
  case "${out}" in
    *"$2"*) ;;
    *) echo "wrong error, wanted '$2', got: ${out}" >&2; exit 1 ;;
  esac
}

reject 's/- pods/- "*"/' "wildcard in ClusterRole c"
reject 's/- pods/- secrets/' "ClusterRole c grants secrets"
reject '0,/- get$/s//- get\n- apiGroups: [""]\n  resources: ["secrets"]\n  verbs: ["get"]/' "ClusterRole c grants secrets"
reject '/name: s$/,/^---/s/- get$/- list/' "must grant only get"
reject '/name: s$/,+1s/ns1/other/' "is not in namespace ns1"
reject 's/^kind: RoleBinding/kind: ClusterRoleBinding/' "must be bound by a RoleBinding"

echo "check-chart-rbac_test: ok"
