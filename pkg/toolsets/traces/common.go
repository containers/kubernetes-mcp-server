package traces

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/google/jsonschema-go/jsonschema"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/instrumentation"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/metrics/prometheus"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/traces/discovery"
	tempoclient "github.com/containers/kubernetes-mcp-server/pkg/obs/traces/tempo"
)

var tempoStackGVK = schema.GroupVersionKind{
	Group:   "tempo.grafana.com",
	Version: "v1alpha1",
	Kind:    "TempoStack",
}

var (
	tempoNamespaceSchema = &jsonschema.Schema{
		Type:        "string",
		Description: "The Kubernetes namespace where the Tempo instance is deployed. Use tempo_list_instances to discover available namespaces.",
	}
	tempoNameSchema = &jsonschema.Schema{
		Type:        "string",
		Description: "The name of the Tempo instance to query. Use tempo_list_instances to discover available instance names.",
	}
	tempoTenantSchema = &jsonschema.Schema{
		Type:        "string",
		Description: "The tenant to query. This parameter is required for multi-tenant instances. Use tempo_list_instances to discover available tenants for each instance.",
	}
)

func hasTempoStackCRD(p api.ClusterInspector) api.TargetCompatibilityFilter {
	return func(ctx context.Context) bool {
		return api.AnyTargetHasGVK(ctx, p, tempoStackGVK)
	}
}

// getTempoClient returns a Tempo client based on the config and tempoNamespace, tempoName and tenant parameters.
// When a static TempoURL is configured, it is used directly without discovery.
// Otherwise, the Tempo instance is resolved via Kubernetes discovery using the provided parameters.
func getTempoClient(params api.ToolHandlerParams) (tempoclient.Loader, error) {
	cfg := getToolsetConfig(params)

	url, err := resolveTempoURL(params)
	if err != nil {
		return nil, err
	}

	tls := strings.HasPrefix(url, "https://")
	var rt http.RoundTripper
	if cfg.TempoURL == "" && toolcfg.AllowsAllNamespaces(cfg.AllowedNamespaces) {
		rt, err = auth.BuildAnonymousRoundTripper(params.Context, params.Config, params.RESTConfig(), tls, cfg.Insecure)
	} else {
		rt, err = auth.BuildRoundTripper(params.Context, params.Config, params.RESTConfig(), cfg.GetAuthMode(), tls, cfg.Insecure)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create round tripper: %w", err)
	}

	rt = instrumentation.RoundTripper(rt, cfg.ClientMetrics, "tempo")

	httpClient := auth.NewHTTPClientWithoutRedirects(rt, tempoclient.RequestTimeout)
	return tempoclient.NewTempoLoader(httpClient, url, kubernetes.LiveBackendLimit(params.Config)), nil
}

func resolveTempoURL(params api.ToolHandlerParams) (string, error) {
	cfg := getToolsetConfig(params)
	if cfg != nil && cfg.TempoURL != "" {
		return cfg.TempoURL, nil
	}

	p := api.WrapParams(params)
	namespace := p.RequiredString("tempoNamespace")
	name := p.RequiredString("tempoName")
	tenant := p.OptionalString("tenant", "")
	if namespace == "" && name == "" {
		return "", fmt.Errorf("tempo URL not configured; set tempo_url/--traces.tempo-url/TEMPO_URL or provide tempoNamespace and tempoName")
	}
	if err := p.Err(); err != nil {
		return "", err
	}
	if namespace == "" {
		return "", errors.New("tempoNamespace parameter must not be empty")
	}
	if name == "" {
		return "", errors.New("tempoName parameter must not be empty")
	}

	if !toolcfg.AllowsAllNamespaces(cfg.AllowedNamespaces) && !slices.Contains(cfg.AllowedNamespaces, namespace) {
		return "", fmt.Errorf("namespace %q is not in allowed_namespaces for Tempo queries (set allowed_namespaces or tempo_url)", namespace)
	}
	if cfg.Resolver != nil || cfg.UseRoute {
		return "", errors.New("set tempo_url to a trusted HTTPS backend URL for Route or custom resolver access")
	}
	instances, err := discovery.ListInstancesInNamespace(params.Context, params.DynamicClient(), nil, namespace)
	if err != nil {
		return "", err
	}

	// Make sure this Tempo instance exists in cluster. Otherwise, an attacker could potentially trick the MCP tool to connect to non-Tempo services.
	instance, err := findInstanceByName(instances, namespace, name)
	if err != nil {
		return "", err
	}

	if instance.Multitenancy {
		if tenant == "" {
			return "", errors.New("tenant parameter must not be empty for multi-tenant instance")
		}
		if !slices.Contains(instance.Tenants, tenant) {
			return "", fmt.Errorf("tenant '%s' does not exist for instance '%s' in namespace '%s'", tenant, name, namespace)
		}
	}

	return instance.GetURL(tenant), nil
}

func findInstanceByName(instances []discovery.TempoInstance, namespace, name string) (discovery.TempoInstance, error) {
	for _, instance := range instances {
		if instance.Namespace == namespace && instance.Name == name {
			return instance, nil
		}
	}

	return discovery.TempoInstance{}, fmt.Errorf("instance '%s' in namespace '%s' not found", name, namespace)
}

func parseTime(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}

	ts, err := prometheus.ParseTimestamp(s)
	if err != nil {
		return 0, err
	}
	return ts.Unix(), nil
}
