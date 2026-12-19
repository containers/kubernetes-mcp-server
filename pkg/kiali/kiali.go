package kiali

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/tlsutil"
)

type Kiali struct {
	cfg                  *config.Config
	bearerToken          string
	kialiURL             string
	kialiInsecure        bool
	certificateAuthority string
	tlsMinVersion        string
	tlsCipherSuites      []string
	requireTLS           func() bool
	// failOpenDNS keeps the reachability verdict true when a probe fails
	// with a temporary DNS error. Only availability checks against
	// operator-configured URLs fail open; discovery probes fail closed so
	// an unconfirmed candidate URL is never cached.
	failOpenDNS bool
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
func NewKiali(cfg *config.Config, kubernetes *rest.Config) (*Kiali, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	if kubernetes == nil {
		return nil, fmt.Errorf("kubernetes rest config is required")
	}
	kiali := &Kiali{
		cfg:             cfg,
		requireTLS:      func() bool { return cfg.RequireTLS.Get() },
		tlsMinVersion:   cfg.TLSMinVersion.Get(),
		tlsCipherSuites: cfg.TLSCipherSuites.Get(),
		bearerToken:     bearerTokenFromRESTConfig(kubernetes),
		// Available() fail-opens on temporary DNS failures so flaky DNS does
		// not disable tools pointed at an operator-configured URL. Discovery
		// probes override this to fail closed.
		failOpenDNS: true,
	}
	if tc, ok := cfg.GetToolsetConfig("kiali"); ok {
		if kc, ok := tc.(*Config); ok && kc != nil {
			kiali.kialiURL = kc.Url
			kiali.kialiInsecure = kc.Insecure
			kiali.certificateAuthority = kc.CertificateAuthority
		}
	}
	if strings.TrimSpace(kiali.kialiURL) == "" {
		// Only reuse a discovered URL when it was stored for this server
		// config and the same cluster credentials (token hash).
		kiali.kialiURL = getDiscoveredURL(cfg, credentialKey(kiali.bearerToken))
	}
	return kiali, nil
}

// validateAndGetURL validates the Kiali client configuration and returns the full URL
// by safely concatenating the base URL with the provided endpoint, avoiding duplicate
// or missing slashes regardless of trailing/leading slashes.
func (k *Kiali) validateAndGetURL(endpoint string) (string, error) {
	if k == nil || k.kialiURL == "" {
		return "", fmt.Errorf("kiali client not initialized")
	}
	baseStr := strings.TrimSpace(k.kialiURL)
	if baseStr == "" {
		return "", fmt.Errorf("kiali server URL not configured")
	}
	baseURL, err := url.Parse(baseStr)
	if err != nil {
		return "", fmt.Errorf("invalid kiali base URL: %w", err)
	}
	if endpoint == "" {
		return baseURL.String(), nil
	}
	// Parse the endpoint to extract path, query, and fragment
	endpoint = strings.TrimSpace(endpoint)
	endpointURL, err := url.Parse(endpoint)

	if err != nil {
		return "", fmt.Errorf("invalid endpoint path: %w", err)
	}
	// Reject absolute URLs - endpoint should be a relative path
	if endpointURL.Scheme != "" || endpointURL.Host != "" {
		return "", fmt.Errorf("endpoint must be a relative path, not an absolute URL")
	}
	resultURL, err := url.JoinPath(baseURL.String(), endpointURL.Path)
	if err != nil {
		return "", fmt.Errorf("failed to join kiali base URL with endpoint path: %w", err)
	}

	u, err := url.Parse(resultURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse joined URL: %w", err)
	}
	u.RawQuery = endpointURL.RawQuery
	u.Fragment = endpointURL.Fragment

	return u.String(), nil
}

func (k *Kiali) createHTTPClient(ctx context.Context) (*http.Client, error) {
	logger := klogutil.FromContext(ctx)
	// Build TLS options based on configuration
	var tlsOpts []tlsutil.TLSConfigOption

	// Apply InsecureSkipVerify if configured
	if k.kialiInsecure {
		tlsOpts = append(tlsOpts, tlsutil.WithInsecureSkipVerify(true))
	}

	// If a custom Certificate Authority is configured, load and add it
	if caValue := strings.TrimSpace(k.certificateAuthority); caValue != "" {
		caPEM, err := os.ReadFile(caValue)
		if err != nil {
			logger.Error(err, "failed to read CA certificate from file, proceeding without custom CA", "ca_file", caValue)
		} else {
			// Start with the host system pool when possible so we don't drop system roots
			var certPool *x509.CertPool
			if systemPool, err := x509.SystemCertPool(); err == nil && systemPool != nil {
				certPool = systemPool
			} else {
				certPool = x509.NewCertPool()
			}
			if ok := certPool.AppendCertsFromPEM(caPEM); ok {
				tlsOpts = append(tlsOpts, tlsutil.WithRootCAs(certPool))
			} else {
				logger.V(0).Info("failed to append provided certificate authority; proceeding without custom CA")
			}
		}
	}

	// Build TLS config from stored min version and cipher suites.
	tlsConfig, err := tlsutil.BuildTLSConfig(k.tlsMinVersion, k.tlsCipherSuites, tlsOpts...)
	if err != nil {
		return nil, fmt.Errorf("failed to build TLS config: %w", err)
	}

	return k.wrapWithTLSEnforcement(&http.Client{
		Transport: &http.Transport{
			TLSClientConfig: tlsConfig,
		},
	}), nil
}

// wrapWithTLSEnforcement wraps the HTTP client with TLS enforcement if require_tls is configured.
func (k *Kiali) wrapWithTLSEnforcement(client *http.Client) *http.Client {
	if k.requireTLS == nil {
		return client
	}
	return config.NewTLSEnforcingClient(client, k.requireTLS)
}

// CurrentAuthorizationHeader returns the Authorization header value that the
// Kiali client is currently configured to use (Bearer <token>), or empty
// if no bearer token is configured.
func (k *Kiali) authorizationHeader() string {
	if k == nil {
		return ""
	}
	token := strings.TrimSpace(k.bearerToken)
	if token == "" {
		return ""
	}
	if strings.HasPrefix(token, "Bearer ") {
		return token
	}
	return "Bearer " + token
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
	authHeader := k.authorizationHeader()
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Kubernetes-MCP-Server", "true")
	client, err := k.createHTTPClient(ctx)
	if err != nil {
		return "", err
	}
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
