#!/usr/bin/env bash
# Creates the 12 seed issues defined in docs/issues-seed.md via `gh issue create`.
# Supports --dry-run (no GitHub API calls) and --create-labels.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SEED_FILE="${ROOT}/docs/issues-seed.md"
REPO="lastseen-operator/lastseen-operator"
DRY_RUN=false
CREATE_LABELS=false

usage() {
  cat <<'USAGE'
Usage: scripts/seed-issues.sh [options]

Options:
  --dry-run           Print the gh issue create commands without creating issues.
  --repo <owner/repo> Target GitHub repository (default: lastseen-operator/lastseen-operator).
  --create-labels     Create/update required area and size labels before creating issues.
  -h, --help          Show this help.
USAGE
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dry-run) DRY_RUN=true; shift ;;
    --repo) REPO="$2"; shift 2 ;;
    --create-labels) CREATE_LABELS=true; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "ERROR: unknown argument: $1" >&2; usage >&2; exit 1 ;;
  esac
done

[[ -f "${SEED_FILE}" ]] || { echo "ERROR: ${SEED_FILE} not found" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "ERROR: python3 is required" >&2; exit 1; }

if [[ "${DRY_RUN}" == false ]]; then
  command -v gh >/dev/null 2>&1 || { echo "ERROR: gh CLI is required (or use --dry-run)" >&2; exit 1; }
  gh auth status >/dev/null 2>&1 || { echo "ERROR: gh is not authenticated; run 'gh auth login'" >&2; exit 1; }
fi

if [[ "${CREATE_LABELS}" == true ]]; then
  labels=(
    "good first issue:7057ff:Good for newcomers"
    "help wanted:008672:Extra attention is needed"
    "area/cli:1d76db:kubectl-lastseen CLI"
    "area/docs:0075ca:Documentation"
    "area/discovery:5319e7:Kubernetes consumer discovery"
    "area/provider:fbca04:Provider evidence adapters"
    "area/helm:0e8a16:Helm chart"
    "area/bench:d93f0b:Falsification benchmark"
    "size/S:c2e0c6:Small task (a few hours)"
    "size/M:fef2c0:Medium task (1-2 days)"
    "size/L:f9d0c4:Large task (multi-day or ADR)"
  )
  for entry in "${labels[@]}"; do
    IFS=: read -r name color desc <<<"${entry}"
    if [[ "${DRY_RUN}" == true ]]; then
      echo "[dry-run] gh label create \"${name}\" --repo \"${REPO}\" --color \"${color}\" --description \"${desc}\" --force"
    else
      gh label create "${name}" --repo "${REPO}" --color "${color}" --description "${desc}" --force
    fi
  done
fi

python3 - "${SEED_FILE}" "${REPO}" "${DRY_RUN}" <<'PY'
import re
import shlex
import subprocess
import sys

seed_file, repo, dry_run_s = sys.argv[1:4]
dry_run = dry_run_s == "true"

with open(seed_file, encoding="utf-8") as fh:
    content = fh.read()

pattern = re.compile(r"^## Issue \d+:\s*(.+?)\s*$", re.MULTILINE)
matches = list(pattern.finditer(content))
if len(matches) != 12:
    sys.stderr.write(f"ERROR: expected 12 issues in {seed_file}, found {len(matches)}\n")
    sys.exit(1)

for idx, m in enumerate(matches):
    title = m.group(1)
    start = m.end()
    end = matches[idx + 1].start() if idx + 1 < len(matches) else len(content)
    section = content[start:end].strip()

    labels_match = re.search(r"^- \*\*Labels:\*\*\s*(.+)$", section, re.MULTILINE)
    if not labels_match:
        sys.stderr.write(f"ERROR: missing Labels line in issue {idx + 1}: {title}\n")
        sys.exit(1)
    labels = re.findall(r"`([^`]+)`", labels_match.group(1))
    if not labels:
        sys.stderr.write(f"ERROR: no backtick-quoted labels in issue {idx + 1}: {title}\n")
        sys.exit(1)

    cmd = ["gh", "issue", "create", "--repo", repo, "--title", title]
    for lbl in labels:
        cmd.extend(["--label", lbl])
    cmd.extend(["--body-file", "-"])

    if dry_run:
        print(f"[dry-run] ({idx + 1}/12) " + " ".join(shlex.quote(c) for c in cmd))
    else:
        print(f"==> Creating issue ({idx + 1}/12): {title}")
        subprocess.run(cmd, input=section + "\n", text=True, check=True)

print(f"Done ({len(matches)} issues {'previewed' if dry_run else 'created'}).")
PY
