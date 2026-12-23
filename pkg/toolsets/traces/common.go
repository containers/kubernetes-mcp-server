package traces

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/google/jsonschema-go/jsonschema"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/instrumentation"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/metrics/prometheus"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/openshift"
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
func getTempoClient(params api.ToolHandlerParams) (tempoclient.Loader, func(), error) {
	cfg := getToolsetConfig(params)
	if err := cfg.ValidateRequireTLS(params.Config.RequireTLS.Get()); err != nil {
		return nil, nil, err
	}

	target, tenant, err := resolveTempoTarget(params)
	if err != nil {
		return nil, nil, err
	}

	httpClient, err := auth.NewClient(params.Context, params.Config, params.RESTConfig(), cfg.GetAuthMode(), target, tempoclient.RequestTimeout)
	if err != nil {
		return nil, nil, err
	}

	instrumented := *httpClient
	instrumented.Transport = instrumentation.RoundTripper(httpClient.Transport, cfg.ClientMetrics, "tempo")
	endpoint := target.URL()
	if tenant != "" {
		endpoint += "/" + url.PathEscape(tenant) + "/tempo"
	}
	return tempoclient.NewTempoLoader(&instrumented, endpoint, kubernetes.LiveBackendLimit(params.Config)), httpClient.CloseIdleConnections, nil
}

// resolveTempoTarget authorizes the backend and returns the validated gateway tenant, if any.
func resolveTempoTarget(params api.ToolHandlerParams) (backend.Target, string, error) {
	cfg := getToolsetConfig(params)
	policy := cfg.backendPolicy(params.Config.RequireTLS.Get())
	if cfg.TempoURL != "" {
		target, err := policy.Resolve(params.Context, &backend.URLRef{URL: cfg.TempoURL})
		return target, "", err
	}

	p := api.WrapParams(params)
	namespace := p.RequiredString("tempoNamespace")
	name := p.RequiredString("tempoName")
	tenant := p.OptionalString("tenant", "")
	if namespace == "" && name == "" {
		return backend.Target{}, "", fmt.Errorf("tempo URL not configured; set tempo_url/--traces.tempo-url/TEMPO_URL or provide tempoNamespace and tempoName")
	}

	if err := p.Err(); err != nil {
		return backend.Target{}, "", err
	}

	if namespace == "" {
		return backend.Target{}, "", errors.New("tempoNamespace parameter must not be empty")
	}

	if name == "" {
		return backend.Target{}, "", errors.New("tempoName parameter must not be empty")
	}

	instance, err := discoverTempoInstance(params, cfg, namespace, name)
	if err != nil {
		return backend.Target{}, "", err
	}

	tenant, err = validateTempoTenant(instance, tenant)
	if err != nil {
		return backend.Target{}, "", err
	}

	target, err := policy.Resolve(params.Context, instance.Reference())
	return target, tenant, err
}

func discoverTempoInstance(params api.ToolHandlerParams, cfg *Config, namespace, name string) (discovery.TempoInstance, error) {
	if !backend.AllowsAllNamespaces(cfg.AllowedNamespaces) && !slices.Contains(cfg.AllowedNamespaces, namespace) {
		return discovery.TempoInstance{}, fmt.Errorf("namespace %q is not in allowed_namespaces for Tempo queries (set allowed_namespaces or tempo_url)", namespace)
	}

	if cfg.UseRoute && cfg.Resolver == nil {
		return discovery.TempoInstance{}, errors.New("use_route is enabled but no Route resolver is configured")
	}

	if cfg.Resolver != nil {
		if _, ok := cfg.Resolver.(*openshift.RouteClient); !ok {
			return discovery.TempoInstance{}, errors.New("set tempo_url to a trusted HTTPS backend URL when using a custom resolver")
		}
	}

	instances, err := discovery.ListInstancesInNamespace(params.Context, params.DynamicClient(), cfg.Resolver, namespace)
	if err != nil {
		return discovery.TempoInstance{}, err
	}

	// Make sure this Tempo instance exists in cluster. Otherwise, an attacker could potentially trick the MCP tool to connect to non-Tempo services.
	return findInstanceByName(instances, namespace, name)
}

func validateTempoTenant(instance discovery.TempoInstance, tenant string) (string, error) {
	if !instance.Multitenancy {
		return "", nil
	}

	if tenant == "" {
		return "", errors.New("tenant parameter must not be empty for multi-tenant instance")
	}

	if !slices.Contains(instance.Tenants, tenant) {
		return "", fmt.Errorf("tenant '%s' does not exist for instance '%s' in namespace '%s'", tenant, instance.Name, instance.Namespace)
	}

	return tenant, nil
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
