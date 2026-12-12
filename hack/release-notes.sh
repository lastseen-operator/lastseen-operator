#!/usr/bin/env bash
# Prints release notes grouped by Conventional Commit type.
# Usage: hack/release-notes.sh <tag>
set -euo pipefail

tag="${1:?usage: $0 <tag>}"
repo="${GITHUB_REPOSITORY:-lastseen-operator/lastseen-operator}"

prev="$(git describe --tags --abbrev=0 --match 'v*' "${tag}^" 2>/dev/null || true)"
range="${tag}"
if [ -n "${prev}" ]; then range="${prev}..${tag}"; fi

log="$(git log --no-merges --format='%s (%h)' "${range}")"
breaking_footers="$(git log --no-merges --format='%s (%h)' --grep='^BREAKING[ -]CHANGE:' "${range}")"

section() {
  if [ -n "$2" ]; then
    printf '## %s\n\n' "$1"
    awk '{ print "- " $0 }' <<<"$2"
    printf '\n'
  fi
}

pick() { grep -E "$1" <<<"${log}" || true; }

breaking="$(printf '%s\n%s\n' "$(pick '^[a-z]+(\([^)]*\))?!:')" "${breaking_footers}" | awk 'NF && !seen[$0]++')"

section "Breaking changes" "${breaking}"
section "Features" "$(pick '^feat(\([^)]*\))?!?:')"
section "Fixes" "$(pick '^fix(\([^)]*\))?!?:')"
section "Documentation" "$(pick '^docs(\([^)]*\))?!?:')"
section "Other changes" "$(grep -vE '^(feat|fix|docs)(\([^)]*\))?!?:' <<<"${log}" || true)"

printf 'Verify the artifacts: https://github.com/%s/blob/%s/docs/RELEASING.md\n' "${repo}" "${tag}"
