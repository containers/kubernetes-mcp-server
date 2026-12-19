package kiali

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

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
	if k == nil || strings.TrimSpace(k.kialiURL) == "" {
		return false
	}
	if k.probeStatus(ctx) {
		return true
	}
	klogutil.FromContext(ctx).V(1).Info("configured Kiali URL failed /api/status probe; disabling Kiali tools",
		"url", k.kialiURL)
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

	client, err := k.createHTTPClient(probeCtx)
	if err != nil {
		klogutil.FromContext(ctx).V(2).Info("kiali status probe: failed to create HTTP client", "error", err)
		return false
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, statusURL, nil)
	if err != nil {
		return false
	}
	if auth := k.authorizationHeader(); auth != "" {
		req.Header.Set("Authorization", auth)
	}

	resp, err := client.Do(req)
	if err != nil {
		if k.failOpenDNS && isTemporaryDNSProbeError(err) {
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

// probeStatusURL probes GET {baseURL}/api/status. failOpenDNS keeps the
// verdict true on temporary DNS errors; pass false for discovery candidates
// so an unconfirmed URL is never accepted or cached.
func probeStatusURL(ctx context.Context, baseURL string, kialiCfg *Config, serverCfg *config.Config, bearerToken string, failOpenDNS bool) bool {
	k := kialiForStatusProbe(baseURL, kialiCfg, serverCfg, bearerToken, failOpenDNS)
	if k == nil {
		return false
	}
	return k.probeStatus(ctx)
}

func kialiForStatusProbe(baseURL string, kialiCfg *Config, serverCfg *config.Config, bearerToken string, failOpenDNS bool) *Kiali {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil
	}

	var insecure bool
	var certificateAuthority string
	if kialiCfg != nil {
		insecure = kialiCfg.Insecure
		certificateAuthority = kialiCfg.CertificateAuthority
	}

	if serverCfg == nil {
		serverCfg = config.New()
	}

	return &Kiali{
		cfg:                  serverCfg,
		bearerToken:          bearerToken,
		kialiURL:             baseURL,
		kialiInsecure:        insecure,
		certificateAuthority: certificateAuthority,
		requireTLS:           func() bool { return serverCfg.RequireTLS.Get() },
		tlsMinVersion:        serverCfg.TLSMinVersion.Get(),
		tlsCipherSuites:      serverCfg.TLSCipherSuites.Get(),
		failOpenDNS:          failOpenDNS,
	}
}

func isHTTPSURL(u string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(u)), "https://")
}

// probeCandidateURLs probes HTTPS candidates first (in parallel). Only if none
// succeed does it fall back to plain HTTP. That way cleartext is never chosen
// when HTTPS works, without racing both schemes. Candidates are untrusted
// discovery guesses, so probes fail closed on temporary DNS errors.
func probeCandidateURLs(ctx context.Context, candidates []string, kialiCfg *Config, serverCfg *config.Config, bearerToken string) (string, bool) {
	if len(candidates) == 0 {
		return "", false
	}
	var httpsCandidates, httpCandidates []string
	for _, c := range candidates {
		if isHTTPSURL(c) {
			httpsCandidates = append(httpsCandidates, c)
		} else {
			httpCandidates = append(httpCandidates, c)
		}
	}
	if url, ok := probeURLGroup(ctx, httpsCandidates, kialiCfg, serverCfg, bearerToken); ok {
		return url, true
	}
	return probeURLGroup(ctx, httpCandidates, kialiCfg, serverCfg, bearerToken)
}

func probeURLGroup(ctx context.Context, candidates []string, kialiCfg *Config, serverCfg *config.Config, bearerToken string) (string, bool) {
	if len(candidates) == 0 {
		return "", false
	}
	if len(candidates) == 1 {
		if probeStatusURL(ctx, candidates[0], kialiCfg, serverCfg, bearerToken, false) {
			return candidates[0], true
		}
		return "", false
	}

	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu    sync.Mutex
		found string
	)
	g, gctx := errgroup.WithContext(probeCtx)
	for _, candidate := range candidates {
		g.Go(func() error {
			if probeStatusURL(gctx, candidate, kialiCfg, serverCfg, bearerToken, false) {
				mu.Lock()
				if found == "" {
					found = candidate
					cancel()
				}
				mu.Unlock()
			}
			return nil
		})
	}
	_ = g.Wait()
	return found, found != ""
}
