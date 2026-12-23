package kiali

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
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

// discoveredURLs holds in-cluster URLs found at runtime by HasKiali when
// toolset_configs.kiali.url is empty. Entries are keyed by the owning
// *config.Config and by a hash of the bearer token used during discovery, so:
//   - a URL discovered under one server config is never reused by another, and
//   - a URL discovered with one cluster's credentials is never reused with
//     another's (NewKiali looks up by the token from its REST config).
//
// Scoped to this package; not a single process-global URL, and does not
// mutate pkg/config or ClusterInspector.
type discoveredURLStore struct {
	mu sync.Mutex
	// byConfig[*config.Config][credentialKey] = url
	byConfig map[*config.Config]map[string]string
}

var discoveredURLs = &discoveredURLStore{}

// credentialKey returns a stable, non-reversible identity for the bearer
// token used to talk to a cluster. Empty tokens share the empty key.
func credentialKey(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *discoveredURLStore) set(cfg *config.Config, credKey, url string) {
	if s == nil || cfg == nil {
		return
	}
	url = strings.TrimSpace(url)
	s.mu.Lock()
	defer s.mu.Unlock()
	if url == "" {
		if m := s.byConfig[cfg]; m != nil {
			delete(m, credKey)
			if len(m) == 0 {
				delete(s.byConfig, cfg)
			}
		}
		return
	}
	if s.byConfig == nil {
		s.byConfig = make(map[*config.Config]map[string]string)
	}
	m := s.byConfig[cfg]
	if m == nil {
		m = make(map[string]string)
		s.byConfig[cfg] = m
	}
	m[credKey] = url
}

func (s *discoveredURLStore) get(cfg *config.Config, credKey string) string {
	if s == nil || cfg == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byConfig[cfg][credKey]
}

func (s *discoveredURLStore) clear(cfg *config.Config) {
	if s == nil || cfg == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byConfig, cfg)
}

func setDiscoveredURL(cfg *config.Config, credKey, url string) {
	discoveredURLs.set(cfg, credKey, url)
}

func getDiscoveredURL(cfg *config.Config, credKey string) string {
	return discoveredURLs.get(cfg, credKey)
}

func clearDiscoveredURLs(cfg *config.Config) {
	discoveredURLs.clear(cfg)
}

// HasKiali reports whether Kiali is reachable: either a configured URL passes
// GET /api/status, or an in-cluster Service URL can be discovered and probed.
// Successful discovery stores the URL in a package-local map keyed by cfg and
// the discovery credential so NewKiali only reuses it for the same server
// config and cluster credentials.
func HasKiali(ctx context.Context, cfg *config.Config, inspector api.ClusterInspector) bool {
	return evaluateKialiAvailability(ctx, cfg, inspector)
}

func evaluateKialiAvailability(ctx context.Context, cfg *config.Config, inspector api.ClusterInspector) bool {
	kialiCfg, cfgOK := kialiConfigFrom(cfg)
	if cfgOK && strings.TrimSpace(kialiCfg.Url) != "" {
		// An explicitly configured URL takes precedence; drop any stale
		// discovery results so they can never be picked up again.
		clearDiscoveredURLs(cfg)
		token := bearerTokenFromInspector(ctx, inspector)
		ok := probeStatusURL(ctx, kialiCfg.Url, kialiCfg, cfg, token, true)
		if !ok {
			klogutil.FromContext(ctx).V(1).Info("configured Kiali URL failed /api/status probe; disabling Kiali tools",
				"url", kialiCfg.Url)
		}
		return ok
	}

	if inspector != nil {
		return discoverInjectAndProbe(ctx, cfg, kialiCfg, inspector)
	}

	clearDiscoveredURLs(cfg)
	return false
}

func discoverInjectAndProbe(ctx context.Context, serverCfg *config.Config, kialiCfg *Config, inspector api.ClusterInspector) bool {
	token := bearerTokenFromInspector(ctx, inspector)
	credKey := credentialKey(token)
	url, crs, ok := discoverAndValidateInternalURL(ctx, inspector, kialiCfg, serverCfg, token)
	if !ok {
		requireTLS := serverCfg != nil && serverCfg.RequireTLS.Get()
		configured := urlDiscoveryNamespaces(kialiCfg)
		url, ok = probeCandidateURLs(ctx, wellKnownInternalURLs(namespacesForServiceDNSProbe(configured, crs), requireTLS), kialiCfg, serverCfg, token)
	}
	if !ok {
		setDiscoveredURL(serverCfg, credKey, "")
		if serverCfg != nil && serverCfg.RequireTLS.Get() {
			klogutil.FromContext(ctx).V(1).Info("Kiali in-cluster discovery failed with require_tls enabled; set [toolset_configs.kiali].url to an HTTPS endpoint")
		}
		return false
	}
	if serverCfg != nil && serverCfg.RequireTLS.Get() {
		if err := config.ValidateURLRequiresTLS(url, "Kiali URL"); err != nil {
			klogutil.FromContext(ctx).V(1).Info("discovered Kiali URL rejected by require_tls", "error", err)
			setDiscoveredURL(serverCfg, credKey, "")
			return false
		}
	}
	storeDiscoveredURL(ctx, serverCfg, credKey, url)
	return true
}

func storeDiscoveredURL(ctx context.Context, serverCfg *config.Config, credKey, url string) {
	setDiscoveredURL(serverCfg, credKey, url)
	klogutil.FromContext(ctx).V(1).Info("stored discovered Kiali URL for client use", "url", url)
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

func wellKnownInternalURLs(namespaces []string, requireTLS bool) []string {
	schemes := serviceURLSchemes(requireTLS)
	out := make([]string, 0, len(namespaces)*len(schemes)*2)
	for _, ns := range namespaces {
		if ns == "" || len(validation.IsDNS1123Label(ns)) > 0 {
			continue
		}
		host := "kiali." + ns + ".svc"
		for _, scheme := range schemes {
			base := scheme + "://" + host + ":20001"
			out = append(out, base, base+"/kiali")
		}
	}
	return out
}
