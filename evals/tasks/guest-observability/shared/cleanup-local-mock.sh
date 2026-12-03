#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"

PID_FILE="${REPO_ROOT}/_output/guest-observability/mock-loki.pid"

if [ ! -f "${PID_FILE}" ]; then
  echo "No local Mock Loki process to clean up"
  exit 0
fi

PID="$(cat "${PID_FILE}")"

if kill -0 "${PID}" 2>/dev/null; then
  kill "${PID}"
  echo "Stopped Mock Loki PID ${PID}"
fi

rm -f "${PID_FILE}"
