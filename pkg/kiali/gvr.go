package kiali

import (
	"context"
	"strings"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
)

// KialiGVK is the GroupVersionKind for the Kiali custom resource installed by
// the Kiali Operator (kialis.kiali.io CRD).
//
// Target-compatibility filtering enables Kiali tools when:
//   - [toolset_configs.kiali].url is set and GET {url}/api/status succeeds, or
//   - no URL is set, a Kiali CRD/CR path can discover a working in-cluster
//     Service URL via ClusterInspector (or well-known Service DNS when the
//     Kiali GVK is present but no cluster client is available).
var KialiGVK = schema.GroupVersionKind{
	Group:   "kiali.io",
	Version: "v1alpha1",
	Kind:    "Kiali",
}

// discoveredService retains the discovery result. NewKiali authorizes it against
// the current configuration before constructing a client.
var discoveredService atomic.Pointer[backend.ServiceRef]

func getDiscoveredService() *backend.ServiceRef { return discoveredService.Load() }

// HasKiali reports whether Kiali is reachable: either a configured URL passes
// GET /api/status, or an in-cluster Service URL can be discovered and probed.
func HasKiali(ctx context.Context, cfg *config.Config, inspector api.ClusterInspector) bool {
	return evaluateKialiAvailability(ctx, cfg, inspector)
}

func evaluateKialiAvailability(ctx context.Context, cfg *config.Config, inspector api.ClusterInspector) bool {
	kialiCfg, cfgOK := kialiConfigFrom(cfg)
	if cfgOK && strings.TrimSpace(kialiCfg.Url) != "" {
		discoveredService.Store(nil)
		token := bearerTokenFromInspector(ctx, inspector)
		ok := probeStatusURL(ctx, kialiCfg.Url, kialiCfg, cfg, token)
		if !ok {
			klogutil.FromContext(ctx).V(1).Info("configured Kiali URL failed /api/status probe; disabling Kiali tools",
				"url", kialiCfg.Url)
		}
		return ok
	}

	if inspector != nil {
		return discoverInjectAndProbe(ctx, cfg, kialiCfg, inspector)
	}

	discoveredService.Store(nil)
	return false
}

func discoverInjectAndProbe(ctx context.Context, serverCfg *config.Config, kialiCfg *Config, inspector api.ClusterInspector) bool {
	token := bearerTokenFromInspector(ctx, inspector)
	service, crs, ok := discoverAndValidateInternalService(ctx, inspector, kialiCfg, serverCfg, token)
	if !ok {
		requireTLS := serverCfg != nil && serverCfg.RequireTLS.Get()
		configured := urlDiscoveryNamespaces(kialiCfg)
		service, ok = probeCandidateServices(ctx, wellKnownServices(namespacesForServiceDNSProbe(configured, crs), requireTLS), kialiCfg, serverCfg, token, inspector)
	}
	if !ok {
		discoveredService.Store(nil)
		if serverCfg != nil && serverCfg.RequireTLS.Get() {
			klogutil.FromContext(ctx).V(1).Info("Kiali in-cluster discovery failed with require_tls enabled; set [toolset_configs.kiali].url to an HTTPS endpoint")
		}
		return false
	}
	discoveredService.Store(&service)
	klogutil.FromContext(ctx).V(1).Info("stored discovered Kiali Service", "namespace", service.Namespace, "service", service.Name)
	return true
}

func kialiConfigFrom(cfg *config.Config) (*Config, bool) {
	if cfg == nil {
		return nil, false
	}
	return kialiConfigFromExtended(cfg.GetToolsetConfig("kiali"))
}

func kialiConfigFromExtended(ext config.ExtendedConfig, ok bool) (*Config, bool) {
	if !ok || ext == nil {
		return nil, false
	}
	kc, ok := ext.(*Config)
	if !ok || kc == nil {
		return nil, false
	}
	return kc, true
}

func bearerTokenFromInspector(ctx context.Context, inspector api.ClusterInspector) string {
	if inspector == nil {
		return ""
	}
	token, err := inspector.BearerToken(ctx).Default()
	if err != nil {
		return ""
	}
	return token
}

func urlDiscoveryNamespaces(kialiCfg *Config) []string {
	if kialiCfg == nil {
		return (&Config{}).URLDiscoveryNamespaces()
	}
	return kialiCfg.URLDiscoveryNamespaces()
}

func wellKnownServices(namespaces []string, requireTLS bool) []backend.ServiceRef {
	schemes := serviceURLSchemes(requireTLS)
	out := make([]backend.ServiceRef, 0, len(namespaces)*len(schemes)*2)
	for _, ns := range namespaces {
		for _, scheme := range schemes {
			for _, root := range []string{"", "/kiali"} {
				out = append(out, backend.ServiceRef{Name: "kiali", Namespace: ns, Port: int(defaultKialiPort), BasePath: root, Scheme: scheme})
			}
		}
	}
	return out
}
