#!/usr/bin/env bash
# Regenerate (or with --check, verify) docs/reference/*.md from config/crd/bases/*.yaml.
# Normally run through `make sync-docs` / `make docs-build`, which create the
# Python virtual environment this script prefers.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PY="${DOCS_PYTHON:-}"
if [[ -z "${PY}" ]]; then
  if [[ -x "${ROOT}/.venv-docs/bin/python" ]]; then
    PY="${ROOT}/.venv-docs/bin/python"
  else
    PY="python3"
  fi
fi
exec "${PY}" "${ROOT}/hack/sync-crd-docs.py" "$@"
