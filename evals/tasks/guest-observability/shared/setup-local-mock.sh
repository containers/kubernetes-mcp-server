#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"

SCENARIO="${GUEST_OBSERVABILITY_SCENARIO:-event129}"
PORT="${GUEST_OBSERVABILITY_LOKI_PORT:-3101}"

RUNTIME_DIR="${REPO_ROOT}/_output/guest-observability"
MOCK_SOURCE="${SCRIPT_DIR}/mock-loki.yaml"
MOCK_SCRIPT="${RUNTIME_DIR}/mock-loki-local.py"
PID_FILE="${RUNTIME_DIR}/mock-loki.pid"
LOG_FILE="${RUNTIME_DIR}/mock-loki.log"

mkdir -p "${RUNTIME_DIR}"

if [ -f "${PID_FILE}" ]; then
  echo "ERROR: Existing mock PID file found: ${PID_FILE}" >&2
  exit 1
fi

if lsof -nP -iTCP:"${PORT}" -sTCP:LISTEN >/dev/null 2>&1; then
  echo "ERROR: Port ${PORT} is already occupied" >&2
  exit 1
fi

python3 - "${MOCK_SOURCE}" "${MOCK_SCRIPT}" "${PORT}" <<'PY'
from pathlib import Path
import ast
import sys

source = Path(sys.argv[1])
destination = Path(sys.argv[2])
port = int(sys.argv[3])

text = source.read_text()
marker = "  server.py: |\n"

if text.count(marker) != 1:
    raise SystemExit("ERROR: server.py block missing")

body = text.split(marker, 1)[1].split("\n---\n", 1)[0]

script = "\n".join(
    line[4:] if line.startswith("    ") else line
    for line in body.splitlines()
)

old = 'HTTPServer(("0.0.0.0", 3100), Handler)'
new = f'HTTPServer(("127.0.0.1", {port}), Handler)'

if script.count(old) != 1:
    raise SystemExit("ERROR: HTTPServer binding mismatch")

script = script.replace(old, new, 1)

ast.parse(script)
destination.write_text(script + "\n")

print("Local Mock Loki extracted successfully")
PY

GUEST_OBSERVABILITY_SCENARIO="${SCENARIO}" \
  python3 "${MOCK_SCRIPT}" >"${LOG_FILE}" 2>&1 &

PID=$!
echo "${PID}" > "${PID_FILE}"

READY=false

for _ in $(seq 1 50); do
  if ! kill -0 "${PID}" 2>/dev/null; then
    echo "ERROR: Mock Loki exited unexpectedly" >&2
    cat "${LOG_FILE}" >&2
    rm -f "${PID_FILE}"
    exit 1
  fi

  if curl -fsS \
    "http://127.0.0.1:${PORT}/ready" \
    >/dev/null 2>&1; then
    READY=true
    break
  fi

  sleep 0.1
done

if [ "${READY}" != true ]; then
  echo "ERROR: Mock Loki failed readiness check" >&2
  kill "${PID}" 2>/dev/null || true
  rm -f "${PID_FILE}"
  exit 1
fi

echo "Mock Loki ready"
echo "Scenario: ${SCENARIO}"
echo "Port: ${PORT}"
echo "PID: ${PID}"
