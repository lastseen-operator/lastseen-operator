#!/usr/bin/env bash
#
# Guards the advisory-only design (docs/adr/001): the controller's ClusterRole
# must stay narrow. Fails on wildcards, and on a few verbs and resources the
# operator must never be granted.
#
# Overrides, used by hack/check-rbac_test.sh:
#   RBAC_ROLE_FILE  generated role manifest   (default config/rbac/role.yaml)
#   RBAC_SRC_DIR    tree scanned for markers  (default .)
set -euo pipefail

role_file="${RBAC_ROLE_FILE:-config/rbac/role.yaml}"
src_dir="${RBAC_SRC_DIR:-.}"
failures=0

report() {
  echo "check-rbac: $*" >&2
  failures=$((failures + 1))
}

if [ ! -f "${role_file}" ]; then
  echo "check-rbac: ${role_file} not found. Run 'make manifests' first." >&2
  exit 2
fi

# Prints only the ClusterRole documents of the manifest. A namespaced Role (for
# example the one that lets the operator read its own audit credential, ADR 001)
# is reviewed separately.
cluster_role_text() {
  awk '
    /^---[[:space:]]*$/ { if (keep) printf "%s", buf; buf = ""; keep = 0; next }
    { buf = buf $0 "\n" }
    /^kind: ClusterRole[[:space:]]*$/ { keep = 1 }
    END { if (keep) printf "%s", buf }
  ' "${role_file}"
}

# 1. No wildcard anywhere in the generated role (list item or inline list).
wildcard_pattern='^[[:space:]]*-[[:space:]]*.?\*.?[[:space:]]*$|\[[^]]*\*[^]]*\]'
if hits="$(grep -nE "${wildcard_pattern}" "${role_file}")"; then
  echo "${hits}" >&2
  report "wildcard found in ${role_file}"
fi

# 2. No wildcard in any RBAC marker in Go source.
if hits="$(grep -rnE --include='*.go' --exclude-dir=bin --exclude-dir=vendor --exclude-dir=.git \
    '\+kubebuilder:rbac:.*\*' "${src_dir}")"; then
  echo "${hits}" >&2
  report "wildcard found in an RBAC marker"
fi

# 3. Verbs and resources the ClusterRole must never contain (docs/adr/001).
for word in delete deletecollection escalate bind impersonate secrets; do
  if hits="$(cluster_role_text | grep -E "^[[:space:]]*-[[:space:]]*.?${word}.?[[:space:]]*$")"; then
    echo "${hits}" >&2
    report "'${word}' must not be granted by the ClusterRole (docs/adr/001)"
  fi
done

if [ "${failures}" -gt 0 ]; then
  echo "check-rbac: ${failures} problem(s) found." >&2
  exit 1
fi
echo "check-rbac: ok"
