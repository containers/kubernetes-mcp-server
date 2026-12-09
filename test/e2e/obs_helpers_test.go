//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/stretchr/testify/require"
)

const (
	defaultObsPrometheusURL   = "http://prometheus-k8s.monitoring.svc:9090"
	defaultObsAlertmanagerURL = "http://alertmanager-main.monitoring.svc:9093"
)

func obsEnvOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func obsPrometheusURL() string {
	return obsEnvOr("OBS_PROMETHEUS_URL", defaultObsPrometheusURL)
}

func obsAlertmanagerURL() string {
	return obsEnvOr("OBS_ALERTMANAGER_URL", defaultObsAlertmanagerURL)
}

// obsMcpClientOptions returns MCP client options for obs e2e.
// When PROMETHEUS_K8S_TOKEN is set (e.g. OpenShift CI), forward it as Authorization
// so metrics toolset auth_mode=header (default) can reach monitoring backends.
func obsMcpClientOptions(endpoint string) []test.McpClientOption {
	opts := []test.McpClientOption{test.WithEndpoint(endpoint)}
	if token := strings.TrimSpace(os.Getenv("PROMETHEUS_K8S_TOKEN")); token != "" {
		opts = append(opts, test.WithHTTPHeaders(map[string]string{
			"Authorization": "Bearer " + token,
		}))
	}
	return opts
}

// obsTracesRBACValues returns Helm values granting the server SA permission
// to list Tempo CRDs (TempoStacks, TempoMonolithics) at cluster scope.
func obsTracesRBACValues() map[string]any {
	return map[string]any{
		"rbac": map[string]any{
			"create": true,
			"extraClusterRoles": []map[string]any{
				{
					"name": "obs-tracing",
					"rules": []map[string]any{
						{
							"apiGroups": []string{"tempo.grafana.com"},
							"resources": []string{"tempostacks", "tempomonolithics"},
							"verbs":     []string{"list"},
						},
					},
				},
			},
			"extraClusterRoleBindings": []map[string]any{
				{
					"name": "view",
					"roleRef": map[string]any{
						"name":     "view",
						"external": true,
					},
				},
				{
					"name": "obs-tracing",
					"roleRef": map[string]any{
						"name": "obs-tracing",
					},
				},
			},
		},
	}
}

// obsLogsRBACValues returns Helm values granting the server SA permission
// to list Loki CRDs (LokiStacks) and Routes at cluster scope.
func obsLogsRBACValues() map[string]any {
	return map[string]any{
		"rbac": map[string]any{
			"create": true,
			"extraClusterRoles": []map[string]any{
				{
					"name": "obs-loki",
					"rules": []map[string]any{
						{
							"apiGroups": []string{""},
							"resources": []string{"namespaces", "pods"},
							"verbs":     []string{"get", "list", "watch"},
						},
						{
							"apiGroups": []string{"loki.grafana.com"},
							"resources": []string{"lokistacks"},
							"verbs":     []string{"get", "list", "watch"},
						},
						{
							"apiGroups": []string{"route.openshift.io"},
							"resources": []string{"routes"},
							"verbs":     []string{"get", "list", "watch"},
						},
						{
							"apiGroups":     []string{"loki.grafana.com"},
							"resources":     []string{"application", "infrastructure", "audit", "network"},
							"resourceNames": []string{"logs"},
							"verbs":         []string{"get"},
						},
					},
				},
			},
			"extraClusterRoleBindings": []map[string]any{
				{
					"name": "view",
					"roleRef": map[string]any{
						"name":     "view",
						"external": true,
					},
				},
				{
					"name": "obs-loki",
					"roleRef": map[string]any{
						"name": "obs-loki",
					},
				},
			},
		},
	}
}

// obsMetricsConfig returns the TOML config for deploying the MCP server
// with observability/metrics toolset pointing at the in-cluster Prometheus.
func obsMetricsConfig() string {
	return fmt.Sprintf(`
toolsets = ["observability/metrics"]

[toolset_configs."observability/metrics"]
prometheus_url = %q
alertmanager_url = %q
`, obsPrometheusURL(), obsAlertmanagerURL())
}

// obsTracesConfig returns the TOML config for deploying the MCP server
// with observability/traces toolset pointing at the in-cluster Tempo.
func obsTracesConfig() string {
	return `
toolsets = ["observability/traces"]
`
}

// obsLogsConfig returns the TOML config for deploying the MCP server
// with observability/logs toolset pointing at the in-cluster Loki.
func obsLogsConfig() string {
	return `
toolsets = ["observability/logs"]
`
}

// obsOtelColConfig returns the TOML config for deploying the MCP server
// with observability/otelcol toolset.
func obsOtelColConfig() string {
	return `
toolsets = ["observability/otelcol"]
`
}

// obsAllConfig returns the TOML config for deploying the MCP server
// with all observability toolsets enabled.
func obsAllConfig() string {
	return fmt.Sprintf(`
toolsets = ["observability/metrics", "observability/traces", "observability/logs", "observability/otelcol"]

[toolset_configs."observability/metrics"]
prometheus_url = %q
alertmanager_url = %q
`, obsPrometheusURL(), obsAlertmanagerURL())
}

// requireObsToolCallSuccess calls a tool and asserts it returns non-error structured content.
func requireObsToolCallSuccess(t *testing.T, mcpClient *test.McpClient, tool string, args map[string]any) string {
	t.Helper()
	return requireToolCallSuccess(t, mcpClient, tool, args)
}

// requireObsToolCallError calls a tool and asserts it returns an error.
func requireObsToolCallError(t *testing.T, mcpClient *test.McpClient, tool string, args map[string]any) string {
	t.Helper()
	return requireToolCallError(t, mcpClient, tool, args)
}

const (
	tempoRetryTimeout  = 60 * time.Second
	tempoRetryInterval = 5 * time.Second
)

// isTransientBackendError reports whether a tool error result is likely a
// temporary connectivity failure against the Tempo backend.
func isTransientBackendError(output string) bool {
	return strings.Contains(output, "connection refused") ||
		strings.Contains(output, "i/o timeout") ||
		strings.Contains(output, "connection reset") ||
		strings.Contains(output, "no such host") ||
		strings.Contains(output, "temporary failure in name resolution") ||
		strings.Contains(output, "TLS handshake timeout")
}

// requireObsToolCallWithRetry calls a tool and retries on transient backend
// connectivity errors (common with Tempo after TempoStack reports Ready).
func requireObsToolCallWithRetry(t *testing.T, mcpClient *test.McpClient, tool string, args map[string]any) string {
	t.Helper()

	deadline := time.Now().Add(tempoRetryTimeout)
	attempt := 0

	for {
		attempt++
		result, err := mcpClient.CallTool(tool, args)
		require.NoError(t, err, "%s transport error", tool)

		output := textContent(result)
		if !result.IsError {
			return output
		}

		if isTransientBackendError(output) && time.Now().Before(deadline) {
			t.Logf("%s attempt %d: transient backend error, retrying in %s: %s",
				tool, attempt, tempoRetryInterval, output)
			time.Sleep(tempoRetryInterval)
			continue
		}

		require.False(t, result.IsError, "%s returned tool error: %s", tool, output)
		return output
	}
}

// detectThanos checks whether the metrics backend is Thanos by looking for
// the thanos_build_info metric.
func detectThanos(t *testing.T, mcpClient *test.McpClient) bool {
	t.Helper()
	output := requireObsToolCallSuccess(t, mcpClient, "get_series", map[string]any{
		"matches": `thanos_build_info{component="query"}`,
	})
	return strings.Contains(output, "thanos_build_info")
}

// skipIfThanos skips the test when the backend is Thanos, which may not
// support all Prometheus API endpoints used by guardrail checks.
func skipIfThanos(t *testing.T, mcpClient *test.McpClient) {
	t.Helper()
	if detectThanos(t, mcpClient) {
		t.Skip("Thanos backend detected — skipping test that requires vanilla Prometheus")
	}
}

// lokiBaseArgs returns the common instance/tenant args for Loki tool tests.
// Instance/tenant values are env-overridable for non-minikube clusters (e.g. OpenShift CI).
func lokiBaseArgs() map[string]any {
	return map[string]any{
		"lokiNamespace": obsEnvOr("OBS_LOKI_NAMESPACE", "obs-loki"),
		"lokiName":      obsEnvOr("OBS_LOKI_NAME", "obs-loki"),
		"tenant":        obsEnvOr("OBS_LOKI_TENANT", "network"),
	}
}

// tempoBaseArgs returns the common instance args for Tempo tool tests.
// Instance values are env-overridable for non-minikube clusters (e.g. OpenShift CI).
func tempoBaseArgs() map[string]any {
	return map[string]any{
		"tempoNamespace": obsEnvOr("OBS_TEMPO_NAMESPACE", "tracing"),
		"tempoName":      obsEnvOr("OBS_TEMPO_NAME", "tempo1"),
	}
}

// mergeLokiArgs merges base Loki args with extra args.
func mergeLokiArgs(extra map[string]any) map[string]any {
	return mergeArgs(lokiBaseArgs(), extra)
}

// mergeTempoArgs merges base Tempo args with extra args.
func mergeTempoArgs(extra map[string]any) map[string]any {
	return mergeArgs(tempoBaseArgs(), extra)
}

// mergeArgs merges base args with extra args; extra wins on key collisions.
func mergeArgs(base, extra map[string]any) map[string]any {
	args := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		args[k] = v
	}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

// parseStructuredContent extracts the structuredContent map from a tool output string.
func parseStructuredContent(t *testing.T, output string) map[string]any {
	t.Helper()
	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &result), "unmarshal tool output")
	sc, ok := result["structuredContent"].(map[string]any)
	require.True(t, ok, "expected structuredContent in result")
	return sc
}
