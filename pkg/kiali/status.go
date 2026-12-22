package kiali

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
)

const (
	statusPath         = "/api/status"
	statusProbeTimeout = time.Second
)

// statusResponse is the subset of Kiali GET /api/status used for reachability checks.
type statusResponse struct {
	Status map[string]any `json:"status"`
}

// Available reports whether the client has a configured URL and Kiali responds to GET /api/status,
// using the same authorization, TLS client, and URL rules as ExecuteRequest. Returns true when
// Kiali is reachable, or when the probe hits a temporary DNS resolution failure (fail open).
func (k *Kiali) Available(ctx context.Context) bool {
	if k == nil || k.target.URL() == "" {
		return false
	}

	if k.probeStatus(ctx) {
		return true
	}

	klogutil.FromContext(ctx).V(1).Info("configured Kiali URL failed /api/status probe; disabling Kiali tools",
		"url", k.target.URL())
	return false
}

func (k *Kiali) probeStatus(ctx context.Context) bool {
	limit, err := k.backendLimit()
	if err != nil {
		return false
	}

	statusURL, err := k.validateAndGetURL(statusPath)
	if err != nil {
		klogutil.FromContext(ctx).V(2).Info("kiali status probe: invalid URL", "error", err)
		return false
	}

	probeCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
	defer cancel()

	client, err := k.createHTTPClient()
	if err != nil {
		klogutil.FromContext(ctx).V(2).Info("kiali status probe: failed to create HTTP client", "error", err)
		return false
	}
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, statusURL, nil)
	if err != nil {
		return false
	}

	resp, err := client.Do(req)
	if err != nil {
		if isTemporaryDNSProbeError(err) {
			klogutil.LogWarn(klogutil.FromContext(ctx),
				"kiali status probe: temporary DNS failure; treating URL as reachable without confirming TLS or HTTP /api/status",
				klogutil.Field("url", statusURL), klogutil.Err(err))
			return true
		}
		klogutil.FromContext(ctx).V(2).Info("kiali status probe failed", "url", statusURL, "error", err)
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := kubernetes.ReadCapped(resp.Body, limit)
	if err != nil {
		return false
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		klogutil.FromContext(ctx).V(2).Info("kiali status probe non-success",
			"url", statusURL, "status_code", resp.StatusCode)
		return false
	}

	var parsed statusResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		klogutil.FromContext(ctx).V(2).Info("kiali status probe: invalid JSON", "error", err)
		return false
	}

	if len(parsed.Status) == 0 {
		klogutil.FromContext(ctx).V(2).Info("kiali status probe: missing status object", "url", statusURL)
		return false
	}

	klogutil.FromContext(ctx).V(2).Info("kiali status probe succeeded", "url", statusURL)
	return true
}

func isTemporaryDNSProbeError(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsTemporary
}

func probeStatusURL(ctx context.Context, baseURL string, kialiCfg *Config, serverCfg *config.Config, bearerToken string) bool {
	if serverCfg == nil {
		serverCfg = config.New()
	}

	target, err := backendPolicy(kialiCfg, serverCfg).Resolve(ctx, &backend.URLRef{URL: baseURL})
	if err != nil {
		klogutil.FromContext(ctx).V(1).Info("Kiali probe target rejected", "error", err)
		return false
	}

	return newKiali(serverCfg, kialiCfg, target, bearerToken).probeStatus(ctx)
}

func probeService(ctx context.Context, service backend.ServiceRef, kialiCfg *Config, serverCfg *config.Config, bearerToken string, inspector api.ClusterInspector) bool {
	target, err := inspector.ResolveBackend(ctx, backendPolicy(kialiCfg, serverCfg), &service).Default()
	if err != nil {
		klogutil.FromContext(ctx).V(1).Info("Kiali Service candidate rejected", "error", err)
		return false
	}

	return newKiali(serverCfg, kialiCfg, target, bearerToken).probeStatus(ctx)
}

// probeCandidateServices prefers HTTPS and then tries policy-authorized HTTP.
func probeCandidateServices(ctx context.Context, candidates []backend.ServiceRef, kialiCfg *Config, serverCfg *config.Config, bearerToken string, inspector api.ClusterInspector) (backend.ServiceRef, bool) {
	if len(candidates) == 0 {
		return backend.ServiceRef{}, false
	}
	if serverCfg == nil {
		serverCfg = config.New()
	}

	var httpsCandidates, httpCandidates []backend.ServiceRef
	for _, c := range candidates {
		if c.Scheme == "http" {
			httpCandidates = append(httpCandidates, c)
		} else {
			httpsCandidates = append(httpsCandidates, c)
		}
	}
	if service, ok := probeServiceGroup(ctx, httpsCandidates, kialiCfg, serverCfg, bearerToken, inspector); ok {
		return service, true
	}
	return probeServiceGroup(ctx, httpCandidates, kialiCfg, serverCfg, bearerToken, inspector)
}

func probeServiceGroup(ctx context.Context, candidates []backend.ServiceRef, kialiCfg *Config, serverCfg *config.Config, bearerToken string, inspector api.ClusterInspector) (backend.ServiceRef, bool) {
	if len(candidates) == 0 {
		return backend.ServiceRef{}, false
	}
	if len(candidates) == 1 {
		if probeService(ctx, candidates[0], kialiCfg, serverCfg, bearerToken, inspector) {
			return candidates[0], true
		}
		return backend.ServiceRef{}, false
	}

	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu    sync.Mutex
		found *backend.ServiceRef
	)
	g, gctx := errgroup.WithContext(probeCtx)
	for _, candidate := range candidates {
		g.Go(func() error {
			if probeService(gctx, candidate, kialiCfg, serverCfg, bearerToken, inspector) {
				mu.Lock()
				if found == nil {
					found = &candidate
					cancel()
				}
				mu.Unlock()
			}
			return nil
		})
	}
	_ = g.Wait()
	if found == nil {
		return backend.ServiceRef{}, false
	}
	return *found, true
}
