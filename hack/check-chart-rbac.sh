#!/usr/bin/env bash
# Checks rendered chart RBAC against docs/adr/001.
# Usage: hack/check-chart-rbac.sh <rendered.yaml> <release-namespace>
set -euo pipefail

if [ "$#" -ne 2 ] || [ ! -s "$1" ]; then
  echo "usage: $0 <non-empty rendered.yaml> <release-namespace>" >&2
  exit 2
fi

awk -v ns="$2" '
  function fail(msg) { print "check-chart-rbac: " msg > "/dev/stderr"; bad = 1 }
  function reset() { kind = ""; name = ""; dns = ""; body = ""; section = ""; ref = "" }
  function flush(   n, i, tok, secrets, t) {
    if (kind == "ClusterRole" || kind == "Role") {
      if (kind == "ClusterRole") clusterroles++
      if (body ~ /aggregationRule/) fail(kind " " name " uses aggregationRule")
      t = body
      gsub(/[]["\047,]/, "\n", t)
      n = split(t, tok, "\n")
      secrets = 0
      for (i = 1; i <= n; i++) {
        gsub(/^[[:space:]]*(-[[:space:]]+)?|[[:space:]]+$/, "", tok[i])
        if (tok[i] == "*" || tok[i] ~ /\/\*$/) fail("wildcard in " kind " " name)
        if (tok[i] == "secrets" || tok[i] ~ /^secrets\//) secrets = 1
      }
      if (secrets && kind == "ClusterRole") fail("ClusterRole " name " grants secrets")
      if (secrets && kind == "Role") {
        secretroles++
        secretrole = name
        if (dns != ns) fail("Role " name " with secrets is not in namespace " ns)
        t = body
        gsub(/[[:space:]"\047]|\[|\]|-|,/, "", t)
        if (t != "apiGroups:resources:secretsverbs:get") fail("Role " name " must grant only get on core secrets")
      }
    }
    if (kind == "RoleBinding" || kind == "ClusterRoleBinding") {
      bkind[++b] = kind; bref[b] = ref; bns[b] = dns
    }
    reset()
  }
  BEGIN { reset() }
  /^[[:space:]]*#/ { next }
  /^---[[:space:]]*$/ { flush(); next }
  /^[^[:space:]-]/ { section = $1; sub(/:.*/, "", section) }
  /^kind:/ { kind = $2 }
  section == "metadata" && /^  name:/ { name = $2 }
  section == "metadata" && /^  namespace:/ { dns = $2 }
  section == "roleRef" && /^  name:/ { ref = $2 }
  section == "rules" && !/^rules:/ { body = body $0 "\n" }
  section == "rules" && /^rules:./ { body = body substr($0, 7) "\n" }
  section == "aggregationRule" { body = body "aggregationRule\n" }
  END {
    flush()
    if (clusterroles == 0) fail("no ClusterRole rendered")
    if (secretroles != 1) fail("expected exactly one Role granting secrets, found " secretroles + 0)
    for (i = 1; i <= b; i++) {
      if (secretrole != "" && bref[i] == secretrole) {
        bound++
        if (bkind[i] != "RoleBinding" || bns[i] != ns) fail("secrets Role must be bound by a RoleBinding in " ns)
      }
    }
    if (secretroles == 1 && bound != 1) fail("expected exactly one binding for the secrets Role, found " bound + 0)
    exit bad
  }
' "$1"

echo "check-chart-rbac: ok"
