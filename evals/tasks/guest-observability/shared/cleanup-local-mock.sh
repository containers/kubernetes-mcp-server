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

  for attempt in {1..30}; do
    if ! kill -0 "${PID}" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done

  if kill -0 "${PID}" 2>/dev/null; then
    echo "ERROR: Mock Loki PID ${PID} did not stop" >&2
    exit 1
  fi

  echo "Stopped Mock Loki PID ${PID}"
fi

rm -f "${PID_FILE}"
