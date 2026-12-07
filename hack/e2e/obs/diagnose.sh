#!/usr/bin/env bash
# Diagnose obs port-forward / backend readiness problems.
#
# Usage: hack/e2e/obs/diagnose.sh {prometheus|alertmanager|tempo|loki|all}
#
# For each requested backend this prints:
#   - the local HTTP probe result (curl exit code, HTTP status, body snippet);
#     for loki both with and without the X-Scope-OrgID tenant header, because the
#     LokiStack passthrough gateway answers 400 to tenant-less requests
#   - the port-forward process state (from the pid file started by make expose-obs)
#   - the captured port-forward log (OBS_PF_LOG_DIR)
#   - cluster-side state: pods and service endpoints in the backend namespace
#
# All checks are best-effort; the script never fails (exit 0) unless called with
# an unknown backend. Safe to run at any time, also while make expose-obs is up.
#
# Env overrides (all optional): KUBECTL, OBS_PF_LOG_DIR, OBS_PF_PID_FILE,
# OBS_LOKI_TENANT. kubectl uses the ambient KUBECONFIG.

set -uo pipefail

KUBECTL="${KUBECTL:-kubectl}"
OBS_PF_LOG_DIR="${OBS_PF_LOG_DIR:-_output/obs-port-forwards}"
OBS_PF_PID_FILE="${OBS_PF_PID_FILE:-.obs-pf.pids}"
OBS_LOKI_TENANT="${OBS_LOKI_TENANT:-network}"

# backend -> "namespace service"
svc_for() {
    case "$1" in
        prometheus)   echo "monitoring prometheus-k8s" ;;
        alertmanager) echo "monitoring alertmanager-main" ;;
        tempo)        echo "tracing tempo-tempo1-query-frontend" ;;
        loki)         echo "obs-loki obs-loki-gateway-http" ;;
    esac
}

# backend -> local readiness URL (same probes make expose-obs waits on)
probe_url() {
    case "$1" in
        prometheus)   echo "http://127.0.0.1:9090/-/ready" ;;
        alertmanager) echo "http://127.0.0.1:9093/-/ready" ;;
        tempo)        echo "http://127.0.0.1:3200/ready" ;;
        # LokiStack passthrough gateway: query endpoint with tenant header
        # (see the Loki readiness note in build/obs.mk).
        loki)         echo "http://127.0.0.1:3100/loki/api/v1/labels" ;;
    esac
}

diagnose() {
    local backend="$1" ns svc url body_file code rc
    read -r ns svc <<<"$(svc_for "$backend")"
    url="$(probe_url "$backend")"

    echo "==== diagnose ${backend}: ${url} ===="

    echo "--- HTTP probe ---"
    body_file="$(mktemp)"
    if [ "$backend" = "loki" ]; then
        code="$(curl -s -o "$body_file" -w '%{http_code}' --max-time 5 \
            -H "X-Scope-OrgID: ${OBS_LOKI_TENANT}" "$url" 2>/dev/null)"
        rc=$?
    else
        code="$(curl -s -o "$body_file" -w '%{http_code}' --max-time 5 "$url" 2>/dev/null)"
        rc=$?
    fi
    echo "curl exit code: ${rc}, HTTP status: ${code:-<none>}"
    if [ -s "$body_file" ]; then
        echo "response body (first 200 bytes): $(head -c 200 "$body_file")"
    fi
    rm -f "$body_file"
    if [ "$backend" = "loki" ]; then
        code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$url" 2>/dev/null)"
        echo "same probe WITHOUT tenant header -> HTTP status: ${code:-<none>} (400 = gateway up, tenant required)"
    fi

    echo "--- port-forward processes (${OBS_PF_PID_FILE}) ---"
    if [ -f "${OBS_PF_PID_FILE}" ]; then
        while read -r pid; do
            [ -z "$pid" ] && continue
            if kill -0 "$pid" 2>/dev/null; then
                local cmd
                cmd="$(ps -o command= -p "$pid" 2>/dev/null)"
                if [ -z "$cmd" ]; then
                    cmd="$(tr '\0' ' ' < "/proc/${pid}/cmdline" 2>/dev/null)"
                fi
                if [ -n "$cmd" ]; then
                    echo "pid ${pid}: alive ($(printf '%s' "$cmd" | head -c 120))"
                else
                    echo "pid ${pid}: alive (command details unavailable)"
                fi
            else
                echo "pid ${pid}: DEAD"
            fi
        done < "${OBS_PF_PID_FILE}"
    else
        echo "no pid file found (make expose-obs not running?)"
    fi

    echo "--- port-forward log (${OBS_PF_LOG_DIR}/${backend}.log) ---"
    tail -n 20 "${OBS_PF_LOG_DIR}/${backend}.log" 2>/dev/null || echo "(no log)"

    echo "--- cluster state (namespace ${ns}) ---"
    "$KUBECTL" -n "$ns" get pods 2>&1 | head -n 15
    "$KUBECTL" -n "$ns" get endpoints "$svc" 2>&1 | head -n 5
    echo
}

case "${1:-}" in
    prometheus|alertmanager|tempo|loki) diagnose "$1" ;;
    all) for b in prometheus alertmanager tempo loki; do diagnose "$b"; done ;;
    *) echo "Usage: $0 {prometheus|alertmanager|tempo|loki|all}" >&2; exit 2 ;;
esac
