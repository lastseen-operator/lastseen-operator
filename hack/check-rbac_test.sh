#!/usr/bin/env bash
#
# Proves hack/check-rbac.sh can fail. Each fault changes exactly one thing from a
# baseline that is first shown to pass.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/check-rbac.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

write_valid_role() {
  cat > "$1" <<'YAML'
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: manager-role
rules:
- apiGroups:
  - ""
  resources:
  - events
  verbs:
  - create
  - patch
- apiGroups:
  - example.test
  resources:
  - widgets
  verbs:
  - get
  - list
  - watch
YAML
}

output=""
status=0

run_check() { # role_file src_dir
  set +e
  output="$(RBAC_ROLE_FILE="$1" RBAC_SRC_DIR="$2" "${script}" 2>&1)"
  status=$?
  set -e
}

expect_pass() { # role_file src_dir name
  run_check "$1" "$2"
  if [ "${status}" -ne 0 ]; then
    echo "FAIL ${3}: expected success, got exit ${status}: ${output}" >&2
    exit 1
  fi
}

expect_fail() { # role_file src_dir name expected_exit expected_substring
  run_check "$1" "$2"
  if [ "${status}" -ne "$4" ]; then
    echo "FAIL ${3}: expected exit ${4}, got ${status}: ${output}" >&2
    exit 1
  fi
  case "${output}" in
    *"$5"*) ;;
    *) echo "FAIL ${3}: output lacks '${5}': ${output}" >&2; exit 1 ;;
  esac
}

mutate() { # name sed_expression
  write_valid_role "${work}/$1.yaml"
  sed -i "$2" "${work}/$1.yaml"
}

mkdir -p "${work}/src_ok" "${work}/src_bad"
printf '%s\n' 'package x' '// +kubebuilder:rbac:groups=example.test,resources=widgets,verbs=get;list;watch' > "${work}/src_ok/x.go"
printf '%s\n' 'package x' '// +kubebuilder:rbac:groups=*,resources=widgets,verbs=get' > "${work}/src_bad/x.go"
write_valid_role "${work}/valid.yaml"

expect_pass "${work}/valid.yaml" "${work}/src_ok" "baseline"

mutate wildcard "s/^  - get\$/  - '*'/"
expect_fail "${work}/wildcard.yaml" "${work}/src_ok" "wildcard verb" 1 "wildcard found"

mutate delete "s/^  - watch\$/  - delete/"
expect_fail "${work}/delete.yaml" "${work}/src_ok" "delete verb" 1 "'delete' must not"

mutate secrets "s/^  - widgets\$/  - secrets/"
expect_fail "${work}/secrets.yaml" "${work}/src_ok" "secrets resource" 1 "'secrets' must not"

expect_fail "${work}/valid.yaml" "${work}/src_bad" "wildcard marker" 1 "RBAC marker"
expect_fail "${work}/missing.yaml" "${work}/src_ok" "missing role file" 2 "not found"

echo "check-rbac_test: all cases passed"
