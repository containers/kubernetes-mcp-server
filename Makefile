# If you update this file, please follow
# https://suva.sh/posts/well-documented-makefiles

.DEFAULT_GOAL := help

PACKAGE = $(shell go list -m)
GIT_COMMIT_HASH = $(shell git rev-parse HEAD)
GIT_VERSION = $(shell git describe --tags --always --dirty)
BUILD_TIME = $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
BINARY_NAME = kubernetes-mcp-server
WEBSITE_URL = https://github.com/containers/kubernetes-mcp-server
LD_FLAGS = -s -w \
	-X '$(PACKAGE)/pkg/version.CommitHash=$(GIT_COMMIT_HASH)' \
	-X '$(PACKAGE)/pkg/version.Version=$(GIT_VERSION)' \
	-X '$(PACKAGE)/pkg/version.BuildTime=$(BUILD_TIME)' \
	-X '$(PACKAGE)/pkg/version.BinaryName=$(BINARY_NAME)' \
	-X '$(PACKAGE)/pkg/version.WebsiteURL=$(WEBSITE_URL)'
COMMON_BUILD_ARGS = -ldflags "$(LD_FLAGS)"

GOLANGCI_LINT = $(shell pwd)/_output/tools/bin/golangci-lint
GOLANGCI_LINT_VERSION ?= v2.14.0

# NPM version should not append the -dirty flag
GIT_TAG_VERSION ?= $(shell echo $(shell git describe --tags --always) | sed 's/^v//')
OSES = darwin linux windows
ARCHS = amd64 arm64
LINUX_EXTRA_ARCHS = s390x ppc64le

CLEAN_TARGETS :=
CLEAN_TARGETS += '$(BINARY_NAME)'
CLEAN_TARGETS += $(foreach os,$(OSES),$(foreach arch,$(ARCHS),$(BINARY_NAME)-$(os)-$(arch)$(if $(findstring windows,$(os)),.exe,)))
CLEAN_TARGETS += $(foreach arch,$(LINUX_EXTRA_ARCHS),$(BINARY_NAME)-linux-$(arch))

# The help will print out all targets with their descriptions organized bellow their categories. The categories are represented by `##@` and the target descriptions by `##`.
# The awk commands is responsible to read the entire set of makefiles included in this invocation, looking for lines of the file as xyz: ## something, and then pretty-format the target and help. Then, if there's a line with ##@ something, that gets pretty-printed as a category.
# More info over the usage of ANSI control characters for terminal formatting: https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info over awk command: http://linuxcommand.org/lc3_adv_awk.php
#
# Notice that we have a little modification on the awk command to support slash in the recipe name:
# origin: /^[a-zA-Z_0-9-]+:.*?##/
# modified /^[a-zA-Z_0-9\/\.-]+:.*?##/
.PHONY: help
help: ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9\/\.-]+:.*?##/ { printf "  \033[36m%-21s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

.PHONY: clean
clean: ## Clean up all build artifacts
	rm -rf $(CLEAN_TARGETS)

.PHONY: build
build: clean tidy format lint ## Build the project
	go build $(COMMON_BUILD_ARGS) -o $(BINARY_NAME) ./cmd/kubernetes-mcp-server

.PHONY: build-multiarch
build-multiarch: ## Build the project for a specific OS/ARCH (used by container multi-arch builds)
	CGO_ENABLED=0 GOOS=$(TARGETOS) GOARCH=$(TARGETARCH) go build $(COMMON_BUILD_ARGS) -o $(BINARY_NAME) ./cmd/kubernetes-mcp-server

.PHONY: build-all-platforms
build-all-platforms: clean tidy format lint ## Build the project for all platforms
	$(foreach os,$(OSES),$(foreach arch,$(ARCHS), \
		GOOS=$(os) GOARCH=$(arch) CGO_ENABLED=0 go build $(COMMON_BUILD_ARGS) -o $(BINARY_NAME)-$(os)-$(arch)$(if $(findstring windows,$(os)),.exe,) ./cmd/kubernetes-mcp-server; \
	))
	$(foreach arch,$(LINUX_EXTRA_ARCHS), \
		GOOS=linux GOARCH=$(arch) CGO_ENABLED=0 go build $(COMMON_BUILD_ARGS) -o $(BINARY_NAME)-linux-$(arch) ./cmd/kubernetes-mcp-server; \
	)

.PHONY: test
test: ## Run the tests
	go test -race -count=1 -v ./...

.PHONY: test-update-snapshots
test-update-snapshots: ## Update test snapshots for toolset tests
	UPDATE_TOOLSETS_JSON=1 go test -count=1 -v ./pkg/mcp

.PHONY: format
format: ## Format the code
	go fmt ./...

.PHONY: tidy
tidy: ## Tidy up the go modules
	go mod tidy

# Download and install the requested golangci-lint version if needed
.PHONY: golangci-lint
golangci-lint:
	@[ "$$($(GOLANGCI_LINT) version --short 2>/dev/null)" = "$(patsubst v%,%,$(GOLANGCI_LINT_VERSION))" ] || { \
		set -e ;\
		case "$$(uname -s)" in \
			MINGW*|MSYS*|CYGWIN*) \
				if ! command -v unzip >/dev/null 2>&1; then \
					shim_dir=$$(mktemp -d); \
					trap 'rm -rf -- "$$shim_dir"' 0; \
					win_root=$$(cygpath -u "$${SYSTEMROOT:-$${SystemRoot:?SystemRoot is not set}}"); \
					WINDOWS_TAR="$$win_root/System32/tar.exe"; \
					"$$WINDOWS_TAR" --version >/dev/null; \
					printf '%s\n' '#!/bin/sh' '[ "$$#" -eq 1 ] || exit 2' \
						'exec "$$WINDOWS_TAR" -xf "$$1"' > "$$shim_dir/unzip"; \
					chmod +x "$$shim_dir/unzip"; \
					PATH="$$shim_dir:$$PATH"; \
					export PATH WINDOWS_TAR; \
				fi ;; \
		esac; \
		curl -sSfL https://golangci-lint.run/install.sh | sh -s -- -b $(shell dirname $(GOLANGCI_LINT)) $(GOLANGCI_LINT_VERSION) ;\
	}

.PHONY: lint
lint: golangci-lint ## Lint the code
	$(GOLANGCI_LINT) run --verbose

.PHONY: update-readme-tools
update-readme-tools: ## Update the README.md and docs/configuration.md files with the latest toolsets
	go run ./internal/tools/update-readme/main.go README.md
	go run ./internal/tools/update-readme/main.go docs/configuration.md

.PHONY: update-codeowners
update-codeowners: ## Generate .github/CODEOWNERS from .github/ownership.json
	go run ./internal/tools/update-codeowners/main.go

.PHONY: check-codeowners
check-codeowners: ## Check that .github/CODEOWNERS matches .github/ownership.json
	go run ./internal/tools/update-codeowners/main.go -check

.PHONY: pre-commit
pre-commit: ## Generate artifacts, format, lint, build, and test before committing
	$(MAKE) test-update-snapshots
	$(MAKE) update-readme-tools
	$(MAKE) update-codeowners
	$(MAKE) check-codeowners
	$(MAKE) build
	$(MAKE) test

##@ Local Development

.PHONY: local-env-setup
local-env-setup: ## Setup complete local development environment with Minikube cluster
	@echo "========================================="
	@echo "Kubernetes MCP Server - Local Setup"
	@echo "========================================="
	$(MAKE) minikube-create-cluster
	$(MAKE) keycloak-install
	$(MAKE) build
	@echo ""
	@echo "========================================="
	@echo "Local environment ready!"
	@echo "========================================="
	@echo ""
	@echo "Configuration file generated:"
	@echo "  _output/config.toml"
	@echo ""
	@echo "First start the Keycloak port-forward in another terminal:"
	@echo "  make keycloak-port-forward"
	@echo ""
	@echo "Run the MCP server with:"
	@echo "  ./$(BINARY_NAME) --config _output/config.toml"
	@echo ""
	@echo "Start MCP Inspector in another terminal:"
	@echo '  NODE_EXTRA_CA_CERTS="$$(pwd)/_output/cert-manager-ca/ca.crt" npx @modelcontextprotocol/inspector@latest'
	@echo ""
	@echo "Connect using Streamable HTTP:"
	@echo "  URL: http://localhost:8008/mcp"
	@echo "  OAuth client ID: mcp-client (no client secret)"
	@echo "  OAuth scopes: openid mcp-server"
	@echo "  Disable Request refresh token"

.PHONY: local-env-setup-kubevirt
local-env-setup-kubevirt: ## Setup complete local development environment with Minikube cluster and KubeVirt
	@echo "========================================="
	@echo "Kubernetes MCP Server - Local Setup"
	@echo "           with KubeVirt"
	@echo "========================================="
	$(MAKE) minikube-create-cluster
	$(MAKE) kubevirt-install
	$(MAKE) build
	@echo ""
	@echo "========================================="
	@echo "Local environment ready!"
	@echo "========================================="
	@echo ""
	@echo "Run the MCP server with:"
	@echo "  ./$(BINARY_NAME)"
	@echo ""
	@echo "Or run with MCP inspector:"
	@echo "  npx @modelcontextprotocol/inspector@latest \$$(pwd)/$(BINARY_NAME)"
	@echo ""
	@echo "KubeVirt is now available!"
	@echo "Check status with: make kubevirt-status"

.PHONY: local-env-setup-hco
local-env-setup-hco: ## Setup complete local development environment with Kind cluster and HCO
	@echo "========================================="
	@echo "Kubernetes MCP Server - Local Setup"
	@echo "            with HCO"
	@echo "========================================="
	$(MAKE) kind-create-cluster
	$(MAKE) hco-install
	$(MAKE) build
	@echo ""
	@echo "========================================="
	@echo "Local environment ready!"
	@echo "========================================="
	@echo ""
	@echo "Run the MCP server with:"
	@echo "  ./$(BINARY_NAME)"
	@echo ""
	@echo "Or run with MCP inspector:"
	@echo "  npx @modelcontextprotocol/inspector@latest \$$(pwd)/$(BINARY_NAME)"
	@echo ""
	@echo "HCO is now available!"
	@echo "Check status with: make hco-status"

.PHONY: local-env-setup-tekton
local-env-setup-tekton: ## Setup complete local development environment with Minikube cluster and Tekton Pipelines
	@echo "========================================="
	@echo "Kubernetes MCP Server - Local Setup"
	@echo "        with Tekton Pipelines"
	@echo "========================================="
	$(MAKE) minikube-create-cluster
	$(MAKE) tekton-install
	$(MAKE) build
	@echo ""
	@echo "========================================="
	@echo "Local environment ready!"
	@echo "========================================="
	@echo ""
	@echo "Run the MCP server with:"
	@echo "  ./$(BINARY_NAME) --toolsets core,config"
	@echo ""
	@echo "Or run with MCP inspector:"
	@echo "  npx @modelcontextprotocol/inspector@latest \$$(pwd)/$(BINARY_NAME) --toolsets core,config"
	@echo ""
	@echo "Tekton Pipelines is now available!"
	@echo "Check status with: make tekton-status"

.PHONY: local-env-setup-kuadrant
local-env-setup-kuadrant: ## Setup complete local development environment with Minikube cluster and Kuadrant MCP Gateway
	@echo "========================================="
	@echo "Kubernetes MCP Server - Local Setup"
	@echo "     with Kuadrant MCP Gateway"
	@echo "========================================="
	$(MAKE) minikube-create-cluster
	$(MAKE) kuadrant-setup
	$(MAKE) build
	@echo ""
	@echo "========================================="
	@echo "Local environment ready!"
	@echo "========================================="
	@echo ""
	@echo "Run the MCP server with:"
	@echo "  ./$(BINARY_NAME)"
	@echo ""
	@echo "Or run with MCP inspector:"
	@echo "  npx @modelcontextprotocol/inspector@latest \$$(pwd)/$(BINARY_NAME)"
	@echo ""
	@echo "Kuadrant MCP Gateway is now available!"
	@echo "Check status with: make kuadrant-status"

.PHONY: local-env-teardown
local-env-teardown: ## Tear down the local Minikube cluster
	$(MAKE) keycloak-remove-host-entry
	$(MAKE) minikube-delete-cluster

.PHONY: print-git-tag-version
print-git-tag-version: ## Print the GIT_TAG_VERSION
	@echo $(GIT_TAG_VERSION)

# Include build configuration files
-include build/*.mk
