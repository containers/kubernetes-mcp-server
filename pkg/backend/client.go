package backend

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/tlsutil"
)

// Options contains the integration's TLS settings and request timeout.
type Options struct {
	TLSMinVersion   string
	TLSCipherSuites []string
	CAData          []byte
	CAFiles         []string
	// Timeout has the same meaning as http.Client.Timeout; zero means no timeout.
	Timeout time.Duration
}

// NewClient creates an HTTP client bound to target's origin and base path.
// bearerToken is the token already selected by the integration's existing auth
// flow. Supply the token without the Bearer prefix. An empty token sends requests
// with the Authorization header removed.
//
// Create a separate client for each selected credential. SDKs may use the client
// directly or its Transport. The transport checks every destination before
// attaching credentials, even if an SDK supplies its own redirect policy.
// Call CloseIdleConnections when retiring it.
func NewClient(target Target, bearerToken string, options Options) (*http.Client, error) {
	if target.base == nil {
		return nil, fmt.Errorf("authorized backend target is required")
	}

	if strings.ContainsAny(bearerToken, " \t\r\n") {
		return nil, fmt.Errorf("backend bearer token must not contain whitespace")
	}

	if options.Timeout < 0 {
		return nil, fmt.Errorf("backend timeout must not be negative")
	}

	roots, err := tlsutil.LoadRootCAs(options.CAData, options.CAFiles...)
	if err != nil {
		return nil, fmt.Errorf("load backend CA certificates: %w", err)
	}

	tlsConfig, err := tlsutil.BuildTLSConfig(options.TLSMinVersion, options.TLSCipherSuites,
		tlsutil.WithRootCAs(roots), tlsutil.WithInsecureSkipVerify(target.allowInsecure))
	if err != nil {
		return nil, fmt.Errorf("build backend TLS config: %w", err)
	}

	// A dedicated wire transport keeps backend TLS and bearer authentication
	// under this package's control.
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}

	return &http.Client{
		Transport: &boundTransport{target: target, token: bearerToken, wire: transport},
		Timeout:   options.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return fmt.Errorf("redirects are not allowed for backend requests")
		},
	}, nil
}

type boundTransport struct {
	target Target
	token  string
	wire   *http.Transport
}

func (t *boundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.target.checkRequest(req); err != nil {
		// RoundTripper owns the body, including when it rejects a request.
		if req != nil && req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}

	if t.target.allowInsecure {
		klogutil.LogWarn(klogutil.FromContext(req.Context()), "Backend request uses insecure transport",
			klogutil.Field("scheme", req.URL.Scheme), klogutil.Field("host", req.URL.Host))
	}

	// Clone SDK requests to keep attached credentials local to this send.
	out := req.Clone(req.Context())
	if out.Header == nil {
		out.Header = make(http.Header)
	}

	// Replace all casings, including noncanonical keys supplied by an SDK, with
	// the credential selected by the auth flow.
	for name := range out.Header {
		if strings.EqualFold(name, "Authorization") {
			delete(out.Header, name)
		}
	}
	if t.token != "" {
		out.Header.Set("Authorization", "Bearer "+t.token)
	}

	return t.wire.RoundTrip(out)
}

func (t *boundTransport) CloseIdleConnections() {
	t.wire.CloseIdleConnections()
}

func (t Target) checkRequest(req *http.Request) error {
	if req == nil || req.URL == nil {
		return fmt.Errorf("backend request URL is required")
	}

	u := req.URL
	if u.Opaque != "" || u.User != nil || u.Fragment != "" || origin(u) != origin(t.base) {
		return fmt.Errorf("backend request must stay on its authorized origin")
	}

	// Bind HTTP Host as well as the URL because gateways route using this value.
	if req.Host != "" && !strings.EqualFold(req.Host, u.Host) {
		return fmt.Errorf("backend request must not override the authorized Host")
	}

	if err := validatePath(u.EscapedPath()); err != nil {
		return err
	}

	prefix := basePath(t.base)
	if u.Path != prefix && !strings.HasPrefix(u.Path, prefix+"/") {
		return fmt.Errorf("backend request must stay within its authorized base path")
	}

	return nil
}
