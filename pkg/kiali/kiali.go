package kiali

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
)

type Kiali struct {
	cfg         *config.Config
	bearerToken string
	target      backend.Target
	options     backend.Options
}

// bearerTokenFromRESTConfig returns the bearer token from an in-cluster or kubeconfig
// REST config (inline token or projected service account token file).
func bearerTokenFromRESTConfig(restConfig *rest.Config) string {
	if restConfig == nil {
		return ""
	}
	if token := strings.TrimSpace(restConfig.BearerToken); token != "" {
		return token
	}
	if path := strings.TrimSpace(restConfig.BearerTokenFile); path != "" {
		contents, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(contents))
	}
	return ""
}

// NewKiali creates a new Kiali instance
func NewKiali(ctx context.Context, cfg *config.Config, kubernetes *rest.Config) (*Kiali, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}

	if kubernetes == nil {
		return nil, fmt.Errorf("kubernetes rest config is required")
	}

	kialiCfg, _ := kialiConfigFrom(cfg)
	if kialiCfg != nil {
		if err := kialiCfg.ValidateRequireTLS(cfg.RequireTLS.Get()); err != nil {
			return nil, err
		}
	}

	policy := backendPolicy(kialiCfg, cfg)
	var target backend.Target
	var err error
	if policy.URL != "" {
		target, err = policy.Resolve(ctx, &backend.URLRef{URL: policy.URL})
	} else if service := getDiscoveredService(); service != nil {
		target, err = policy.Resolve(ctx, service)
	}
	if err != nil {
		return nil, fmt.Errorf("resolve Kiali backend: %w", err)
	}

	return newKiali(cfg, kialiCfg, target, bearerTokenFromRESTConfig(kubernetes)), nil
}

func backendPolicy(kialiCfg *Config, serverCfg *config.Config) backend.Policy {
	policy := backend.Policy{AllowedNamespaces: urlDiscoveryNamespaces(kialiCfg)}
	if serverCfg != nil {
		policy.ClusterDomain = serverCfg.DefaultClusterDomain.Get()
	}

	if kialiCfg != nil {
		policy.URL = strings.TrimSpace(kialiCfg.Url)
		requireTLS := serverCfg != nil && serverCfg.RequireTLS.Get()
		policy.AllowInsecure = kialiCfg.Insecure && !requireTLS
	}
	return policy
}

func newKiali(cfg *config.Config, kialiCfg *Config, target backend.Target, bearerToken string) *Kiali {
	options := backend.Options{
		TLSMinVersion:   cfg.TLSMinVersion.Get(),
		TLSCipherSuites: cfg.TLSCipherSuites.Get(),
	}
	if kialiCfg != nil && strings.TrimSpace(kialiCfg.CertificateAuthority) != "" {
		options.CAFiles = []string{kialiCfg.CertificateAuthority}
	}

	return &Kiali{cfg: cfg, bearerToken: bearerToken, target: target, options: options}
}

// validateAndGetURL validates the Kiali client configuration and returns the full URL
// by safely concatenating the base URL with the provided endpoint, avoiding duplicate
// or missing slashes regardless of trailing/leading slashes.
func (k *Kiali) validateAndGetURL(endpoint string) (string, error) {
	if k == nil || k.target.URL() == "" {
		return "", fmt.Errorf("kiali client not initialized")
	}

	if endpoint == "" {
		return k.target.URL(), nil
	}

	// Parse the endpoint path and query; fragments are not part of HTTP requests.
	endpoint = strings.TrimSpace(endpoint)
	endpointURL, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid endpoint path: %w", err)
	}

	// Reject absolute URLs - endpoint should be a relative path
	if endpointURL.Scheme != "" || endpointURL.Host != "" {
		return "", fmt.Errorf("endpoint must be a relative path, not an absolute URL")
	}

	resultURL, err := url.JoinPath(k.target.URL(), endpointURL.Path)
	if err != nil {
		return "", fmt.Errorf("failed to join kiali base URL with endpoint path: %w", err)
	}

	u, err := url.Parse(resultURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse joined URL: %w", err)
	}

	u.RawQuery = endpointURL.RawQuery

	return u.String(), nil
}

func (k *Kiali) createHTTPClient() (*http.Client, error) {
	token := strings.TrimPrefix(strings.TrimSpace(k.bearerToken), "Bearer ")
	return backend.NewClient(k.target, token, k.options)
}

func (k *Kiali) backendLimit() (int64, error) {
	// Unreachable today: NewKiali rejects a nil config and stores it. The error
	// is defense against a future bug that builds a Kiali without one.
	if k == nil {
		return kubernetes.BackendLimit(nil)
	}
	return kubernetes.BackendLimit(k.cfg)
}

// ExecuteRequest executes an HTTP request (optionally with a body) and handles common error scenarios.
func (k *Kiali) ExecuteRequest(ctx context.Context, endpoint string, arguments map[string]any) (string, error) {
	limit, err := k.backendLimit()
	if err != nil {
		return "", err
	}

	ApiCallURL, err := k.validateAndGetURL(endpoint)
	if err != nil {
		return "", err
	}

	if arguments == nil {
		arguments = make(map[string]any)
	}
	arguments["mcp_mode"] = "true"

	jsonData, err := json.Marshal(arguments)
	if err != nil {
		return "", fmt.Errorf("failed to marshal arguments: %w", err)
	}

	klogutil.FromContext(ctx).V(0).Info("kiali API call", "url.full", ApiCallURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ApiCallURL, strings.NewReader(string(jsonData)))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Kubernetes-MCP-Server", "true")
	client, err := k.createHTTPClient()
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := kubernetes.ReadCapped(resp.Body, limit)
	if err != nil {
		if kubernetes.IsResponseTooLarge(err) {
			return "", err
		}
		return "", fmt.Errorf("failed to read response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if len(respBody) > 0 {
			return "", fmt.Errorf("kiali API error: %s", strings.TrimSpace(string(respBody)))
		}
		return "", fmt.Errorf("kiali API error: status %d", resp.StatusCode)
	}
	return string(respBody), nil
}
