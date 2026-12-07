# Observability toolset e2e / eval infrastructure (Prometheus, Tempo Operator, Loki Operator)
# Installs the operator-managed backends required by the obs toolsets.

OBS_SETUP_SCRIPT = hack/e2e/obs/setup.sh
OBS_PF_PID_FILE ?= .obs-pf.pids
# Port-forward stdout/stderr is captured here to debug failing port-forwards.
OBS_PF_LOG_DIR ?= _output/obs-port-forwards
# Tenant used by the obs-loki log generator and the obs eval/e2e tasks
# (see test/e2e/manifests/obs/loki/extras/kubernetes/01_log_generator.yaml).
OBS_LOKI_TENANT ?= network
# Diagnose script run automatically when a port-forward or readiness check fails.
OBS_DIAG_SCRIPT = hack/e2e/obs/diagnose.sh
# Forwards the make-level kubectl / paths / tenant to the diagnose script.
OBS_DIAG = KUBECTL='$(KUBECTL)' OBS_PF_LOG_DIR='$(OBS_PF_LOG_DIR)' OBS_PF_PID_FILE='$(OBS_PF_PID_FILE)' OBS_LOKI_TENANT='$(OBS_LOKI_TENANT)' $(OBS_DIAG_SCRIPT)

##@ Obs Toolset E2E

.PHONY: obs-setup
obs-setup: kubectl ## Install obs stacks (Prometheus, Tempo, Loki) into existing cluster
	KUBECONFIG=$(shell pwd)/_output/kubeconfig $(OBS_SETUP_SCRIPT) up

.PHONY: obs-setup-prometheus
obs-setup-prometheus: kubectl ## Install only Prometheus stack
	KUBECONFIG=$(shell pwd)/_output/kubeconfig $(OBS_SETUP_SCRIPT) up --stacks prometheus

.PHONY: obs-setup-tempo
obs-setup-tempo: kubectl ## Install only Tempo stack (Tempo Operator + TempoStack CRs)
	KUBECONFIG=$(shell pwd)/_output/kubeconfig $(OBS_SETUP_SCRIPT) up --stacks tempo

.PHONY: obs-setup-loki
obs-setup-loki: kubectl ## Install only Loki stack (Loki Operator + LokiStack CR)
	KUBECONFIG=$(shell pwd)/_output/kubeconfig $(OBS_SETUP_SCRIPT) up --stacks loki

.PHONY: obs-teardown
obs-teardown: kubectl ## Remove obs stacks from cluster
	KUBECONFIG=$(shell pwd)/_output/kubeconfig $(OBS_SETUP_SCRIPT) down

.PHONY: e2e-setup-obs
e2e-setup-obs: e2e-setup obs-setup ## Full e2e setup with obs stacks (cluster + image + Prometheus + Tempo + Loki)

##@ Obs Toolset Evals

# Port-forward backends so a host-local MCP server (make run-server) can reach them.
# Port-forward layout for local MCP + evals. Loki uses host :3100 (MCP uses :8080).
#
# Loki readiness note: the LokiStack passthrough gateway (svc/obs-loki-gateway-http,
# port 8080) only proxies the Loki API and rejects every request without an
# X-Scope-OrgID tenant header with HTTP 400; its /ready and /live endpoints live on a
# separate admin port (:9090) that the gateway-http Service does not expose. Loki
# readiness must therefore be probed on a real query endpoint with the tenant header.
.PHONY: expose-obs
expose-obs: kubectl ## Port-forward Prometheus, Alertmanager, Tempo, Loki for local MCP server
	@if [ -f $(OBS_PF_PID_FILE) ]; then $(MAKE) stop-obs; fi
	@rm -f $(OBS_PF_PID_FILE)
	@mkdir -p $(OBS_PF_LOG_DIR)
	@echo "Port-forwarding obs backends..."
	@$(KUBECTL) -n monitoring port-forward svc/prometheus-k8s 9090:9090 >$(OBS_PF_LOG_DIR)/prometheus.log 2>&1 & echo $$! >> $(OBS_PF_PID_FILE)
	@$(KUBECTL) -n monitoring port-forward svc/alertmanager-main 9093:9093 >$(OBS_PF_LOG_DIR)/alertmanager.log 2>&1 & echo $$! >> $(OBS_PF_PID_FILE)
	@$(KUBECTL) -n tracing port-forward svc/tempo-tempo1-query-frontend 3200:3200 >$(OBS_PF_LOG_DIR)/tempo.log 2>&1 & echo $$! >> $(OBS_PF_PID_FILE)
	@$(KUBECTL) -n obs-loki port-forward svc/obs-loki-gateway-http 3100:8080 >$(OBS_PF_LOG_DIR)/loki.log 2>&1 & echo $$! >> $(OBS_PF_PID_FILE)
	@sleep 2
	@for pid in $$(cat $(OBS_PF_PID_FILE)); do \
		if ! kill -0 $$pid 2>/dev/null; then \
			echo "Port-forward PID $$pid failed to start"; \
			$(OBS_DIAG) all; \
			$(MAKE) stop-obs; \
			exit 1; \
		fi; \
	done
	@# Readiness failures intentionally leave the port-forwards running so that
	@# `make diagnose-obs` can inspect the live state afterwards.
	@timeout 60s bash -c 'until curl -sf http://127.0.0.1:9090/-/ready >/dev/null; do sleep 1; done' \
		&& echo "Prometheus ready at http://127.0.0.1:9090" \
		|| { echo "Prometheus did not become ready"; $(OBS_DIAG) prometheus; exit 1; }
	@timeout 30s bash -c 'until curl -sf http://127.0.0.1:9093/-/ready >/dev/null; do sleep 1; done' \
		&& echo "Alertmanager ready at http://127.0.0.1:9093" \
		|| { echo "Alertmanager did not become ready"; $(OBS_DIAG) alertmanager; exit 1; }
	@timeout 30s bash -c 'until curl -sf http://127.0.0.1:3200/ready >/dev/null; do sleep 1; done' \
		&& echo "Tempo ready at http://127.0.0.1:3200" \
		|| { echo "Tempo did not become ready"; $(OBS_DIAG) tempo; exit 1; }
	@timeout 60s bash -c 'until curl -sf -H "X-Scope-OrgID: $(OBS_LOKI_TENANT)" http://127.0.0.1:3100/loki/api/v1/labels >/dev/null; do sleep 1; done' \
		&& echo "Loki gateway ready at http://127.0.0.1:3100 (tenant $(OBS_LOKI_TENANT))" \
		|| { echo "Loki gateway did not become ready"; $(OBS_DIAG) loki; exit 1; }

.PHONY: stop-obs
stop-obs: ## Stop obs port-forwards started by expose-obs
	@if [ -f $(OBS_PF_PID_FILE) ]; then \
		while read -r PID; do \
			echo "Stopping obs port-forward (PID: $$PID)"; \
			kill $$PID 2>/dev/null || true; \
		done < $(OBS_PF_PID_FILE); \
		rm -f $(OBS_PF_PID_FILE); \
	else \
		echo "No $(OBS_PF_PID_FILE) file found"; \
	fi

OBS_DIAG_BACKEND ?= all

.PHONY: diagnose-obs
diagnose-obs: kubectl ## Diagnose obs port-forwards / backends (HTTP probe, pid state, cluster state)
	@$(OBS_DIAG) $(OBS_DIAG_BACKEND)

.PHONY: setup-obs-evals
setup-obs-evals: obs-setup expose-obs ## Install obs stacks and expose backends for local evals

OBS_TOOLSETS ?= observability/metrics,observability/traces,observability/logs,observability/otelcol

.PHONY: run-obs-evals
run-obs-evals: build expose-obs ## Run obs mcpchecker suite (requires obs-setup; exposes backends + MCP server + evals)
	@set -e; \
	trap '$(MAKE) stop-server stop-obs' EXIT; \
	$(MAKE) run-server TOOLSETS='$(OBS_TOOLSETS)' MCP_CONFIG_DIR=dev/config/mcp-configs; \
	$(MAKE) run-evals SUITE=obs; \
	echo ""; \
	echo "Obs evals finished. Target pass rate: >= 80% tasks and assertions."
