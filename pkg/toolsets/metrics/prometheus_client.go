package metrics

import (
	"fmt"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	promapi "github.com/prometheus/client_golang/api"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/metrics/alertmanager"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/metrics/prometheus"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
)

type contextKey string

const (
	testPromClientKey contextKey = "testPromClient"
	testAMClientKey   contextKey = "testAMClient"
)

// getConfig retrieves the observability metrics toolset configuration from params.
func getConfig(params api.ToolHandlerParams) *Config {
	if cfg, ok := toolcfg.From(params, ToolsetName); ok {
		if obsCfg, ok := cfg.(*Config); ok {
			return obsCfg
		}
	}
	// Return default config if not found
	return &Config{}
}

// getPromClient creates a Prometheus client using the toolset configuration.
func getPromClient(params api.ToolHandlerParams) (prometheus.Loader, func(), error) {
	if client, ok := params.Value(testPromClientKey).(prometheus.Loader); ok {
		return client, func() {}, nil
	}

	cfg := getConfig(params)

	if cfg.PrometheusURL == "" {
		return nil, nil, fmt.Errorf("prometheus_url not configured")
	}

	if err := cfg.ValidateRequireTLS(params.Config.RequireTLS.Get()); err != nil {
		return nil, nil, err
	}

	target, err := cfg.backendPolicy(cfg.PrometheusURL, params.Config.RequireTLS.Get()).Resolve(params.Context, &backend.URLRef{URL: cfg.PrometheusURL})
	if err != nil {
		return nil, nil, err
	}

	// Get guardrails configuration
	guardrails, err := cfg.GetGuardrails()
	if err != nil {
		klogutil.LogWarn(klogutil.FromContext(params.Context), "Failed to parse guardrails configuration", klogutil.Err(err))
	}

	apiConfig, closeClient, err := buildAPIConfig(params, target)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create API config: %w", err)
	}

	promClient, err := prometheus.NewPrometheusLoader(apiConfig)
	if err != nil {
		closeClient()
		return nil, nil, fmt.Errorf("failed to create Prometheus client: %w", err)
	}

	promClient.WithGuardrails(guardrails)

	return promClient, closeClient, nil
}

// buildAPIConfig creates a Prometheus API config using the configured auth mode.
func buildAPIConfig(params api.ToolHandlerParams, target backend.Target) (promapi.Config, func(), error) {
	httpClient, err := auth.NewClient(params.Context, params.Config, params.RESTConfig(), getConfig(params).GetAuthMode(), target, 0)
	if err != nil {
		return promapi.Config{}, nil, err
	}

	// Prometheus and Alertmanager read the body inside their client libraries.
	// The wrapper stops that read at max_backend_response_bytes.
	bounded := *httpClient
	bounded.Transport = kubernetes.NewBackendResponseRoundTripper(httpClient.Transport, kubernetes.LiveBackendLimit(params.Config))

	return promapi.Config{
		Address: target.URL(),
		Client:  &bounded,
	}, httpClient.CloseIdleConnections, nil
}

// getAlertmanagerClient creates an Alertmanager client using the toolset configuration.
func getAlertmanagerClient(params api.ToolHandlerParams) (alertmanager.Loader, func(), error) {
	if client, ok := params.Value(testAMClientKey).(alertmanager.Loader); ok {
		return client, func() {}, nil
	}

	cfg := getConfig(params)

	alertmanagerURL := cfg.AlertmanagerURL
	if alertmanagerURL == "" {
		return nil, nil, fmt.Errorf("alertmanager_url not configured")
	}

	if err := cfg.ValidateRequireTLS(params.Config.RequireTLS.Get()); err != nil {
		return nil, nil, err
	}

	target, err := cfg.backendPolicy(alertmanagerURL, params.Config.RequireTLS.Get()).Resolve(params.Context, &backend.URLRef{URL: alertmanagerURL})
	if err != nil {
		return nil, nil, err
	}

	apiConfig, closeClient, err := buildAPIConfig(params, target)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create API config: %w", err)
	}

	amClient, err := alertmanager.NewAlertmanagerClient(apiConfig)
	if err != nil {
		closeClient()
		return nil, nil, fmt.Errorf("failed to create Alertmanager client: %w", err)
	}

	return amClient, closeClient, nil
}
