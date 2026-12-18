#!/usr/bin/env bash
# Records a genuine terminal session of the Lastseen Kind demo or quickstart
# into docs/assets/quickstart.cast (asciicast v2 format).
#
# Uses `asciinema rec` if installed; otherwise falls back to a real Python 3
# PTY capture that writes a spec-compliant asciicast v2 file.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${ROOT}/docs/assets/quickstart.cast"
MODE="demo"
COLS=100
ROWS=30

usage() {
  cat <<'USAGE'
Usage: scripts/record-demo.sh [options]

Options:
  --mode <demo|quickstart>  What to record:
                              demo       - ./demo/3am-cronjob/run.sh (default)
                              quickstart - ./scripts/test-quickstart.sh
  --output <path>           Output .cast file (default: docs/assets/quickstart.cast)
  --cols <n>                Terminal columns (default: 100)
  --rows <n>                Terminal rows (default: 30)
  -h, --help                Show this help.
USAGE
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode) MODE="$2"; shift 2 ;;
    --output) OUT="$2"; shift 2 ;;
    --cols) COLS="$2"; shift 2 ;;
    --rows) ROWS="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "ERROR: unknown argument: $1" >&2; usage >&2; exit 1 ;;
  esac
done

case "${MODE}" in
  demo)
    CMD="${ROOT}/demo/3am-cronjob/run.sh"
    TITLE="Lastseen 3 AM CronJob Demo (advisory-only)"
    ;;
  quickstart)
    CMD="${ROOT}/scripts/test-quickstart.sh"
    TITLE="Lastseen Kind Quickstart (advisory-only)"
    ;;
  *)
    echo "ERROR: --mode must be 'demo' or 'quickstart' (got '${MODE}')" >&2
    exit 1
    ;;
esac

[[ -x "${CMD}" ]] || { echo "ERROR: ${CMD} is missing or not executable" >&2; exit 1; }
mkdir -p "$(dirname "${OUT}")"

if command -v asciinema >/dev/null 2>&1; then
  echo "==> Recording with asciinema into ${OUT}"
  exec asciinema rec \
    --overwrite \
    --cols "${COLS}" \
    --rows "${ROWS}" \
    --title "${TITLE}" \
    --command "${CMD}" \
    "${OUT}"
fi

command -v python3 >/dev/null 2>&1 || {
  echo "ERROR: neither asciinema nor python3 is available on PATH" >&2
  exit 1
}

echo "==> asciinema not found; recording real PTY session with python3 into ${OUT}"
exec python3 - "${OUT}" "${COLS}" "${ROWS}" "${TITLE}" "${CMD}" <<'PY'
import errno
import fcntl
import json
import os
import pty
import select
import struct
import subprocess
import sys
import termios
import time

out_path, cols_s, rows_s, title, cmd = sys.argv[1:6]
cols, rows = int(cols_s), int(rows_s)

master_fd, slave_fd = pty.openpty()
fcntl.ioctl(slave_fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))

env = os.environ.copy()
env.setdefault("TERM", "xterm-256color")
env["COLUMNS"] = str(cols)
env["LINES"] = str(rows)

start_wall = int(time.time())
start_mono = time.monotonic()

proc = subprocess.Popen(
    [cmd],
    stdin=slave_fd,
    stdout=slave_fd,
    stderr=slave_fd,
    env=env,
    close_fds=True,
)
os.close(slave_fd)

with open(out_path, "w", encoding="utf-8", newline="\n") as fh:
    header = {
        "version": 2,
        "width": cols,
        "height": rows,
        "timestamp": start_wall,
        "title": title,
        "env": {"TERM": env["TERM"], "SHELL": env.get("SHELL", "/bin/bash")},
    }
    fh.write(json.dumps(header) + "\n")
    fh.flush()

    while True:
        rlist, _, _ = select.select([master_fd], [], [], 0.2)
        if rlist:
            try:
                data = os.read(master_fd, 4096)
            except OSError as exc:
                if exc.errno == errno.EIO:
                    break
                raise
            if not data:
                break
            sys.stdout.buffer.write(data)
            sys.stdout.buffer.flush()
            elapsed = round(time.monotonic() - start_mono, 6)
            text = data.decode("utf-8", errors="replace")
            fh.write(json.dumps([elapsed, "o", text]) + "\n")
            fh.flush()
        elif proc.poll() is not None:
            break

os.close(master_fd)
rc = proc.wait()
if rc != 0:
    sys.stderr.write(f"Recorded command exited with status {rc}\n")
    sys.exit(rc)
sys.stderr.write(f"Saved real PTY recording to {out_path}\n")
PY
