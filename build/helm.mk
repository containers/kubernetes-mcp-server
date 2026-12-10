##@ Helm Chart build targets

HELM_CHART_DIR = ./charts/kubernetes-mcp-server
HELM_CHART_VERSION_BASE = $(shell grep '^version:' $(HELM_CHART_DIR)/Chart.yaml | awk '{print $$2}')
HELM_CHART_VERSION ?= $(HELM_CHART_VERSION_BASE)
HELM_PACKAGE_DIR = ./_output/helm-packages
HELM_REGISTRY ?= ghcr.io
HELM_REGISTRY_ORG ?= containers
HELM_CHART_NAME = kubernetes-mcp-server

KUBECONFORM = $(shell pwd)/_output/tools/bin/kubeconform
KUBECONFORM_VERSION ?= latest

HELM_DOCS = $(shell pwd)/_output/tools/bin/helm-docs
HELM_DOCS_VERSION ?= v1.14.2

CLEAN_TARGETS += $(HELM_PACKAGE_DIR)

# Download and install helm-docs if not already installed
.PHONY: helm-docs-install
helm-docs-install:
	@[ -f $(HELM_DOCS) ] || { \
		set -e ;\
		echo "Installing helm-docs to $(HELM_DOCS)..." ;\
		mkdir -p $(shell dirname $(HELM_DOCS)) ;\
		TMPDIR=$$(mktemp -d) ;\
		OS=$$(uname -s | tr '[:upper:]' '[:lower:]') ;\
		ARCH=$$(uname -m | sed 's/x86_64/x86_64/;s/aarch64/arm64/;s/arm64/arm64/') ;\
		curl -L https://github.com/norwoodj/helm-docs/releases/download/$(HELM_DOCS_VERSION)/helm-docs_$$(echo $(HELM_DOCS_VERSION) | sed 's/^v//')_$${OS}_$${ARCH}.tar.gz | tar xz -C $$TMPDIR ;\
		mv $$TMPDIR/helm-docs $(HELM_DOCS) ;\
		rm -rf $$TMPDIR ;\
	}

.PHONY: helm-docs
helm-docs: helm-docs-install ## Generate Helm chart documentation using helm-docs
	$(HELM_DOCS) -c $(HELM_CHART_DIR) -t README.md.gotmpl

.PHONY: helm-lint
helm-lint: helm ## Lint the Helm chart
	$(HELM) lint $(HELM_CHART_DIR)

.PHONY: helm-template
helm-template: helm ## Render Helm chart templates (dry run)
	$(HELM) template test-release $(HELM_CHART_DIR) --set ingress.host=localhost --debug

# Download and install kubeconform if not already installed
.PHONY: kubeconform
kubeconform:
	@[ -f $(KUBECONFORM) ] || { \
		set -e ;\
		echo "Installing kubeconform to $(KUBECONFORM)..." ;\
		mkdir -p $(shell dirname $(KUBECONFORM)) ;\
		TMPDIR=$$(mktemp -d) ;\
		curl -L https://github.com/yannh/kubeconform/releases/$(KUBECONFORM_VERSION)/download/kubeconform-$(shell uname -s | tr '[:upper:]' '[:lower:]')-$(shell uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz | tar xz -C $$TMPDIR ;\
		mv $$TMPDIR/kubeconform $(KUBECONFORM) ;\
		rm -rf $$TMPDIR ;\
	}

.PHONY: helm-validate
helm-validate: helm kubeconform ## Validate Helm chart manifests with kubeconform
	@echo "Validating with default values..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) --set ingress.host=localhost | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@echo ""
	@echo "Validating with tpl-exercising values..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/tpl-test-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@echo ""
	@echo "Validating with configmap-numeric-test values..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/configmap-numeric-test-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@echo ""
	@echo "Validating with metrics port and sidecar values..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/metrics-sidecar-test-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/metrics-sidecar-test-values.yaml --show-only templates/service.yaml 2>&1); \
	if echo "$$output" | grep -q 'name: metrics\|name: proxy-metrics'; then echo "FAIL: application Service exposes a metrics port"; exit 1; else echo "PASS: application Service has no metrics ports"; fi
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/metrics-sidecar-test-values.yaml --show-only templates/metrics-service.yaml 2>&1); \
	if echo "$$output" | grep -q 'type: ClusterIP' && echo "$$output" | grep -q 'targetPort: metrics' && echo "$$output" | grep -q 'name: proxy-metrics'; then echo "PASS: metrics Service is ClusterIP with the metrics and sidecar ports"; else echo "FAIL: metrics Service"; exit 1; fi
	@echo ""
	@echo "Testing the ServiceMonitor without config.metrics_port..."
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) --set ingress.host=localhost --set metrics.serviceMonitor.enabled=true --set service.targetPort=proxy --show-only templates/metrics-service.yaml 2>&1); \
	if echo "$$output" | grep -q 'port: 8080' && echo "$$output" | grep -q 'targetPort: http$$'; then echo "PASS: metrics Service targets the container's http port, not service.targetPort"; else echo "FAIL: metrics Service without metrics_port"; exit 1; fi
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/tls-test-values.yaml --set metrics.serviceMonitor.enabled=true --show-only templates/servicemonitor.yaml 2>&1); \
	if echo "$$output" | grep -q 'port: metrics' && echo "$$output" | grep -q 'scheme: https'; then echo "PASS: ServiceMonitor scrapes the metrics port over https with TLS on"; else echo "FAIL: ServiceMonitor with TLS and no metrics_port"; exit 1; fi
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) --set ingress.host=localhost 2>&1); \
	if echo "$$output" | grep -q 'metrics-service.yaml'; then echo "FAIL: metrics Service rendered without the ServiceMonitor"; exit 1; else echo "PASS: no metrics Service without the ServiceMonitor"; fi
	@echo ""
	@echo "Validating with Gateway API HTTPRoute values..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/httproute-test-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@echo ""
	@echo "Validating with configured prompts values..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/prompts-test-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/prompts-test-values.yaml | grep -q "Show me the logs for pod {{name}} in {{namespace}}" || { echo "error: prompt placeholders were not rendered as {{name}}/{{namespace}}"; exit 1; }'
	@echo ""
	@echo "Validating with TLS enabled..."
	@bash -o pipefail -c '$(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/tls-test-values.yaml | $(KUBECONFORM) -strict -summary -ignore-missing-schemas'
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/tls-test-values.yaml 2>&1); \
	failed=0; \
	if echo "$$output" | grep -q -- '--tls-cert\|--tls-key'; then echo "FAIL: TLS still passed as CLI flags"; failed=1; else echo "PASS: no --tls-cert / --tls-key args"; fi; \
	if ! echo "$$output" | grep -q 'tls_cert = "/etc/tls/tls.crt"'; then echo "FAIL: ConfigMap missing tls_cert"; failed=1; else echo "PASS: ConfigMap has tls_cert"; fi; \
	if ! echo "$$output" | grep -q 'tls_key = "/etc/tls/tls.key"'; then echo "FAIL: ConfigMap missing tls_key"; failed=1; else echo "PASS: ConfigMap has tls_key"; fi; \
	if [ $$failed -eq 1 ]; then echo ""; echo "TLS ConfigMap test FAILED"; exit 1; fi; \
	echo ""; echo "TLS ConfigMap test PASSED"
	@echo ""
	@echo "Testing ConfigMap numeric .0 cleanup..."
	@output=$$($(HELM) template test-release $(HELM_CHART_DIR) -f $(HELM_CHART_DIR)/ci/configmap-numeric-test-values.yaml 2>&1); \
	failed=0; \
	if echo "$$output" | grep -q 'log_level = 2\.0'; then echo "FAIL: log_level has unwanted .0 suffix"; failed=1; else echo "PASS: log_level integer .0 stripped"; fi; \
	if echo "$$output" | grep -q 'positive_port = 8080\.0'; then echo "FAIL: positive_port has unwanted .0 suffix"; failed=1; else echo "PASS: positive_port integer .0 stripped"; fi; \
	if echo "$$output" | grep -q 'zero_value = 0\.0'; then echo "FAIL: zero_value has unwanted .0 suffix"; failed=1; else echo "PASS: zero_value integer .0 stripped"; fi; \
	if echo "$$output" | grep -q 'negative_offset = -5\.0'; then echo "FAIL: negative_offset has unwanted .0 suffix"; failed=1; else echo "PASS: negative_offset integer .0 stripped"; fi; \
	if ! echo "$$output" | grep -q 'v2\.0'; then echo "FAIL: authorization_url should preserve v2.0"; failed=1; else echo "PASS: authorization_url preserves v2.0"; fi; \
	if ! echo "$$output" | grep -q 'v3\.0'; then echo "FAIL: some_url should preserve v3.0"; failed=1; else echo "PASS: some_url preserves v3.0"; fi; \
	if [ $$failed -eq 1 ]; then echo ""; echo "ConfigMap numeric cleanup test FAILED"; exit 1; fi; \
	echo ""; echo "ConfigMap numeric cleanup test PASSED"

.PHONY: helm-package
helm-package: helm-lint helm-template ## Package the Helm chart (supports HELM_CHART_VERSION override)
	@mkdir -p $(HELM_PACKAGE_DIR)
	@echo "Updating Chart.yaml for packaging..."
	@sed -i.bak -e "s/version: .*/version: $(HELM_CHART_VERSION)/" \
	             -e "s/appVersion: .*/appVersion: \"$(GIT_TAG_VERSION)\"/" \
	             $(HELM_CHART_DIR)/Chart.yaml
	@echo "Updated Chart.yaml:"
	@cat $(HELM_CHART_DIR)/Chart.yaml
	$(HELM) package $(HELM_CHART_DIR) --destination $(HELM_PACKAGE_DIR)
	@mv $(HELM_CHART_DIR)/Chart.yaml.bak $(HELM_CHART_DIR)/Chart.yaml
	@echo "Chart packaged as version $(HELM_CHART_VERSION)"

.PHONY: helm-push
helm-push: helm-package ## Push Helm chart to OCI registry (assumes helm registry login has been performed)
	@chart_package=$$(ls $(HELM_PACKAGE_DIR)/$(HELM_CHART_NAME)-*.tgz 2>/dev/null | head -n 1); \
	if [ -z "$$chart_package" ]; then echo "Error: No chart package found in $(HELM_PACKAGE_DIR)"; exit 1; fi; \
	echo "Pushing chart package: $$chart_package"; \
	$(HELM) push "$$chart_package" oci://$(HELM_REGISTRY)/$(HELM_REGISTRY_ORG)/charts


.PHONY: helm-verify
helm-verify: helm ## Verify chart installation from OCI registry
	@echo "Testing chart template rendering from OCI registry..."
	$(HELM) template test-install oci://$(HELM_REGISTRY)/$(HELM_REGISTRY_ORG)/charts/$(HELM_CHART_NAME) \
		--set ingress.host=localhost --version $(HELM_CHART_VERSION) --debug

.PHONY: helm-publish
helm-publish: helm-package helm-push helm-verify ## Package, push, and verify Helm chart release
	@echo "Helm chart $(HELM_CHART_NAME) version $(HELM_CHART_VERSION) published successfully"

# Print the Helm chart version
.PHONY: helm-print-chart-version
helm-print-chart-version:
	@echo $(HELM_CHART_VERSION)

# Print the Helm chart name
.PHONY: helm-print-chart-name
helm-print-chart-name:
	@echo $(HELM_CHART_NAME)

# Print the Helm registry
.PHONY: helm-print-registry
helm-print-registry:
	@echo $(HELM_REGISTRY)
