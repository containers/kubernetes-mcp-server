package netobserv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

// NetObserv is an HTTP client for the NetObserv console plugin backend API.
type NetObserv struct {
	cfg             *config.Config
	bearerToken     string
	bearerTokenFile string
	target          backend.Target
	options         backend.Options
}

// NewNetObserv creates a client using toolset config, cluster detection, and the Kubernetes REST config.
func NewNetObserv(ctx context.Context, cfg *config.Config, restConfig *rest.Config, discoveryClient discovery.DiscoveryInterface, detected ...EffectiveConfig) (*NetObserv, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}

	if restConfig == nil {
		return nil, fmt.Errorf("kubernetes rest config is required")
	}

	isOpenShift := clusterIsOpenShiftFromDiscovery(discoveryClient)
	resolved, trustedNamespace := resolveClientConfig(ctx, cfg, isOpenShift, detected)
	target, err := resolved.resolveTarget(ctx, trustedNamespace, isOpenShift, cfg.RequireTLS.Get())
	if err != nil {
		return nil, err
	}

	return &NetObserv{
		cfg:             cfg,
		bearerToken:     strings.TrimSpace(restConfig.BearerToken),
		bearerTokenFile: strings.TrimSpace(restConfig.BearerTokenFile),
		target:          target,
		options:         clientOptions(cfg, restConfig, resolved.CertificateAuthority),
	}, nil
}

// resolveClientConfig copies shared configuration before applying detected values
// and defaults. Namespace trust comes only from configuration, never detection.
func resolveClientConfig(ctx context.Context, cfg *config.Config, isOpenShift bool, detected []EffectiveConfig) (Config, string) {
	resolved := Config{}
	if tc, ok := cfg.GetToolsetConfig(ToolsetConfigKey); ok {
		if parsed, ok := tc.(*Config); ok && parsed != nil {
			resolved = *parsed
		}
	}

	trustedNamespace := resolved.Namespace
	if trustedNamespace == "" {
		trustedNamespace = DefaultPluginNamespace
	}
	if len(detected) > 0 && detected[0].Found {
		resolved.ApplyDetectedEndpoint(detected[0])
	}
	resolved.applyDefaults(ctx, isOpenShift)
	return resolved, trustedNamespace
}

func (c *Config) resolveTarget(ctx context.Context, trustedNamespace string, isOpenShift, requireTLS bool) (backend.Target, error) {
	if requireTLS && c.Insecure {
		return backend.Target{}, fmt.Errorf("insecure is not allowed when require_tls is enabled")
	}

	policy := backend.Policy{
		URL:               strings.TrimSpace(c.Url),
		AllowedNamespaces: []string{trustedNamespace},
		AllowInsecure:     c.Insecure && !requireTLS,
	}
	if policy.URL != "" {
		return policy.Resolve(ctx, &backend.URLRef{URL: policy.URL})
	}

	namespace, service, port := c.Namespace, c.Service, c.Port
	if namespace == "" {
		namespace = DefaultPluginNamespace
	}
	if service == "" {
		service = DefaultPluginService
	}
	if port == 0 {
		port = DefaultPluginPort
	}
	scheme := "https"
	if !c.serviceUsesTLS(isOpenShift) {
		scheme = "http"
	}

	return policy.Resolve(ctx, &backend.ServiceRef{Namespace: namespace, Name: service, Port: port, Scheme: scheme})
}

func clientOptions(cfg *config.Config, restConfig *rest.Config, certificateAuthority string) backend.Options {
	options := backend.Options{
		TLSMinVersion:   cfg.TLSMinVersion.Get(),
		TLSCipherSuites: cfg.TLSCipherSuites.Get(),
		CAData:          restConfig.CAData,
		Timeout:         DefaultPluginHTTPTimeout,
	}
	for _, file := range []string{restConfig.CAFile, certificateAuthority} {
		if file != "" {
			options.CAFiles = append(options.CAFiles, file)
		}
	}
	return options
}

func (n *NetObserv) validateAndGetURL(endpoint string) (string, error) {
	if n == nil || n.target.URL() == "" {
		return "", fmt.Errorf("netobserv client not initialized")
	}

	baseURL, err := url.Parse(n.target.URL())
	if err != nil {
		return "", fmt.Errorf("invalid netobserv base URL: %w", err)
	}

	if endpoint == "" {
		return baseURL.String(), nil
	}

	endpoint = strings.TrimSpace(endpoint)
	endpointURL, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid endpoint path: %w", err)
	}

	if endpointURL.Scheme != "" || endpointURL.Host != "" {
		return "", fmt.Errorf("endpoint must be a relative path, not an absolute URL")
	}

	resultURL, err := url.JoinPath(baseURL.String(), endpointURL.Path)
	if err != nil {
		return "", fmt.Errorf("failed to join netobserv base URL with endpoint path: %w", err)
	}

	u, err := url.Parse(resultURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse joined URL: %w", err)
	}

	u.RawQuery = endpointURL.RawQuery
	return u.String(), nil
}

func (n *NetObserv) createHTTPClient(ctx context.Context) (*http.Client, error) {
	token, err := auth.ReadToken(ctx, &rest.Config{BearerToken: n.bearerToken, BearerTokenFile: n.bearerTokenFile}, auth.AuthModeKubeConfig)
	if err != nil {
		return nil, err
	}

	return backend.NewClient(n.target, strings.TrimPrefix(strings.TrimSpace(token), "Bearer "), n.options)
}

func (n *NetObserv) backendLimit() (int64, error) {
	// Unreachable today: NewNetObserv rejects a nil config and stores it. The
	// error is defense against a future bug that builds a NetObserv without one.
	if n == nil {
		return kubernetes.BackendLimit(nil)
	}
	return kubernetes.BackendLimit(n.cfg)
}

// ExecuteGet performs a GET request against the plugin API with query parameters derived from arguments.
func (n *NetObserv) ExecuteGet(ctx context.Context, endpoint string, arguments map[string]any) (string, error) {
	response, err := n.executeGet(ctx, endpoint, arguments, "application/json", false)
	if err != nil {
		return "", err
	}
	return response.Body, nil
}

func (n *NetObserv) executeGet(ctx context.Context, endpoint string, arguments map[string]any, accept string, truncate bool) (GetResponse, error) {
	requestURL, err := n.validateAndGetURL(endpoint)
	if err != nil {
		return GetResponse{}, err
	}
	return n.executeGetAbsolute(ctx, requestURL, arguments, accept, truncate)
}

func (n *NetObserv) executeGetAbsolute(ctx context.Context, requestURL string, arguments map[string]any, accept string, truncate bool) (GetResponse, error) {
	limit, err := n.backendLimit()
	if err != nil {
		return GetResponse{}, err
	}

	u, err := url.Parse(requestURL)
	if err != nil {
		return GetResponse{}, fmt.Errorf("failed to parse request URL: %w", err)
	}

	query := ArgumentsToValues(PrepareQueryArguments(arguments))
	u.RawQuery = query.Encode()
	klogutil.LogInfo(klogutil.FromContext(ctx).V(0), "netobserv API call", klogutil.Field("url", u.Redacted()))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return GetResponse{}, err
	}

	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("X-Kubernetes-MCP-Server", "true")
	client, err := n.createHTTPClient(ctx)
	if err != nil {
		return GetResponse{}, err
	}
	defer client.CloseIdleConnections()

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return GetResponse{}, fmt.Errorf("netobserv API call canceled or timed out waiting for %s: %w", u.Redacted(), err)
		}
		return GetResponse{}, fmt.Errorf("netobserv API call to %s failed: %w", u.Redacted(), err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, readErr := kubernetes.ReadLimited(resp.Body, limit)
	if readErr != nil && !kubernetes.IsResponseTooLarge(readErr) {
		return GetResponse{}, fmt.Errorf("failed to read response body: %w", readErr)
	}

	// Flow export keeps the prefix. JSON calls still fail closed.
	if kubernetes.IsResponseTooLarge(readErr) && !truncate {
		return GetResponse{}, readErr
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if len(respBody) > 0 {
			return GetResponse{}, fmt.Errorf("netobserv API error (status %d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		return GetResponse{}, fmt.Errorf("netobserv API error: status %d", resp.StatusCode)
	}

	if kubernetes.IsResponseTooLarge(readErr) {
		text, _, err := kubernetes.AcceptTruncated(respBody, readErr)
		return GetResponse{Body: text}, err
	}

	return GetResponse{Body: string(respBody)}, nil
}
