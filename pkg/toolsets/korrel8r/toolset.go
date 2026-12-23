// Package korrel8r adapts the upstream Korrel8r MCP tools to this server.
package korrel8r

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/openshift"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets"
	"github.com/google/jsonschema-go/jsonschema"
	k8rauth "github.com/korrel8r/korrel8r/pkg/api/auth"
	k8rmcp "github.com/korrel8r/korrel8r/pkg/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
)

const ToolsetName = "observability/korrel8r"

// toolPrefix disambiguates the upstream tool names from other toolsets.
const toolPrefix = "korrel8r_"

// defaultTimeout is a backstop against a hung connection to the Korrel8r
// backend. It is deliberately longer than Korrel8r's own request deadline
// (if one is configured on the backend) so
// that the server's timeout, error, or truncated partial result wins over a
// client-side cut-off. Raise it with the timeout option if the backend is
// tuned for longer traversals.
const defaultTimeout = 2 * time.Minute

// Config selects the Korrel8r REST server, authentication source and request timeout.
type Config struct {
	// URL of the Korrel8r REST server. If empty, Korrel8r Services are discovered in the cluster.
	URL      string        `toml:"url,omitempty"`
	AuthMode auth.AuthMode `toml:"auth_mode,omitempty"`
	// Timeout bounds a single REST call, e.g. "5m". Defaults to defaultTimeout.
	Timeout time.Duration `toml:"timeout,omitempty"`
	// UseRoute resolves discovered Services through OpenShift Routes, so the
	// server can run outside the cluster. Installs an OpenShift Resolver when
	// Resolver is nil.
	UseRoute bool `toml:"use_route,omitempty"`
	// Resolver resolves discovered Services to external URLs. nil means
	// in-cluster service DNS. Not exposed in TOML; set programmatically or via UseRoute.
	Resolver discovery.EndpointResolver `toml:"-"`
}

// applyUseRouteResolver installs the OpenShift resolver when UseRoute is set
// and no Resolver is provided. Call only during config setup, not from handlers.
func (c *Config) applyUseRouteResolver() {
	if c == nil || !c.UseRoute || c.Resolver != nil {
		return
	}
	c.Resolver = &openshift.RouteClient{}
}

// RouteClient resolves a Service to the Route with the same name.
var _ discovery.EndpointResolver = (*openshift.RouteClient)(nil)

// configHint names the option that fixes the endpoint.
var configHint = fmt.Sprintf("set [toolset_configs.%q].url", ToolsetName)

// toolsetConfig returns the Korrel8r configuration in c. A missing
// configuration means discovery with default settings.
func toolsetConfig(c *config.Config) (*Config, error) {
	if c == nil {
		return nil, errors.New("no server config available")
	}
	ext, ok := c.GetToolsetConfig(ToolsetName)
	if !ok {
		return &Config{}, nil
	}
	cfg, ok := ext.(*Config)
	if !ok {
		return nil, fmt.Errorf("invalid korrel8r configuration type %T", ext)
	}
	return cfg, nil
}

// urlConfigured reports whether c sets a Korrel8r url.
func urlConfigured(c *config.Config) bool {
	cfg, err := toolsetConfig(c)
	return err == nil && cfg.URL != ""
}

func (c *Config) getAuthMode() auth.AuthMode {
	if c.AuthMode == "" {
		return auth.AuthModeHeader
	}
	return c.AuthMode
}

func (c *Config) getTimeout() time.Duration {
	if c.Timeout <= 0 {
		return defaultTimeout
	}
	return c.Timeout
}

// parseURL validates a backend URL.
func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("invalid korrel8r url %q: an http(s) URL is required", raw)
	}
	// The upstream client concatenates baseURL and its API paths as strings.
	// Queries, fragments and userinfo would be misplaced or leak credentials.
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return nil, fmt.Errorf("invalid korrel8r url %q: userinfo, query and fragment are not supported", raw)
	}
	return u, nil
}

func (c *Config) Validate() error {
	if c.AuthMode != "" {
		if _, err := auth.ParseAuthMode(string(c.AuthMode)); err != nil {
			return err
		}
	}
	if c.Timeout < 0 {
		return fmt.Errorf("invalid korrel8r timeout %v: must not be negative", c.Timeout)
	}
	// Install the resolver before concurrent handlers run.
	c.applyUseRouteResolver()
	if c.URL == "" {
		return nil // Discovered at call time.
	}
	_, err := parseURL(c.URL)
	return err
}

func init() {
	config.RegisterToolsetConfig(ToolsetName, func(_ context.Context, p toml.Primitive, md toml.MetaData) (config.ExtendedConfig, error) {
		var cfg Config
		if err := md.PrimitiveDecode(p, &cfg); err != nil {
			return nil, err
		}
		cfg.applyUseRouteResolver()
		return &cfg, nil
	})
	toolsets.Register(&Toolset{})
}

// Toolset adapts the upstream Korrel8r tools. The zero value is ready to use.
type Toolset struct {
	mu       sync.Mutex
	backends map[backendKey]*backend // Shared by all callers, at most maxBackends.
}

var (
	_ api.Toolset           = (*Toolset)(nil)
	_ config.ExtendedConfig = (*Config)(nil)
)

func (*Toolset) GetName() string { return ToolsetName }
func (*Toolset) GetDescription() string {
	return "Correlate Kubernetes resources with logs, metrics, alerts, and traces using Korrel8r."
}
func (*Toolset) GetPrompts(context.Context, api.ToolsetContext) []api.ServerPrompt     { return nil }
func (*Toolset) GetResources(context.Context, api.ToolsetContext) []api.ServerResource { return nil }
func (*Toolset) GetResourceTemplates(context.Context, api.ToolsetContext) []api.ServerResourceTemplate {
	return nil
}

// consoleTools build links into the OpenShift web console. They are dead
// weight on a cluster that has no console, so they are filtered out there.
var consoleTools = map[string]bool{
	k8rmcp.GetConsole:    true,
	k8rmcp.ShowInConsole: true,
}

// openShiftRouteGVK stands in for "this is an OpenShift cluster, so it may have a
// web console". Route is the signal the core toolset already uses.
var openShiftRouteGVK = k8sschema.GroupVersionKind{Group: "route.openshift.io", Version: "v1", Kind: "Route"}

// GetTools mechanically converts the upstream tool definitions. Upstream
// remains the owner of schemas, descriptions and handlers. Without a configured
// url, the instance parameters and korrel8r_list_instances are added; with one,
// the endpoint is fixed, there is no instance to choose, and the tools make no
// Kubernetes API calls at all.
func (ts *Toolset) GetTools(ctx context.Context, tc api.ToolsetContext) []api.ServerTool {
	fixedURL := urlConfigured(tc.Config)
	// With a fixed url no Kubernetes API call is made: the caller's token comes
	// from the request, the TLS trust and the kubeconfig token from the REST
	// config, neither of which needs Kubernetes permissions.
	rbac := api.RBACNone()
	if !fixedURL {
		rbac = rbacKorrel8rDiscovery()
	}
	// Discovery runs only if the console tools survive the other filters, and
	// AnyTargetHasGVK fails open, so a discovery failure keeps them visible.
	inspector := tc.Inspector
	consoleCompatible := func(ctx context.Context) bool {
		if inspector == nil {
			return true
		}
		return api.AnyTargetHasGVK(ctx, inspector, openShiftRouteGVK)
	}
	tools := make([]api.ServerTool, 0, len(k8rmcp.ToolNames))
	for _, name := range k8rmcp.ToolNames {
		binding, ok := k8rmcp.BindTool(nil, name)
		if !ok {
			// The server must keep listing tools after an upstream change; skip
			// the unknown one and say so in the logs.
			klogutil.FromContext(ctx).Error(nil, "Unknown korrel8r tool, skipping", "tool", name)
			continue
		}
		t := binding.Tool
		tool := api.ServerTool{
			Tool: api.Tool{
				Name:         toolPrefix + name,
				Description:  toolNameReplacer.Replace(t.Description),
				Annotations:  annotations(t.Annotations),
				InputSchema:  schema(t.InputSchema),
				OutputSchema: schema(t.OutputSchema),
			},
			RBAC:         rbac,
			ClusterAware: new(false),
			Handler:      ts.handler(name),
		}
		if !fixedURL {
			addInstanceParams(tool.Tool.InputSchema)
		}
		if consoleTools[name] {
			tool.TargetCompatibilityFilters = []api.TargetCompatibilityFilter{consoleCompatible}
		}
		tools = append(tools, tool)
	}
	if fixedURL {
		return tools
	}
	return append(tools, listInstancesTool())
}

// Only quoted tool references are rewritten; ordinary prose is left alone.
var toolNameReplacer = func() *strings.Replacer {
	replacements := make([]string, 0, len(k8rmcp.ToolNames)*2)
	for _, name := range k8rmcp.ToolNames {
		replacements = append(replacements, "'"+name+"'", "'"+toolPrefix+name+"'")
	}
	return strings.NewReplacer(replacements...)
}()

func annotations(a *mcp.ToolAnnotations) api.ToolAnnotations {
	if a == nil {
		return api.ToolAnnotations{}
	}
	return api.ToolAnnotations{
		Title:           a.Title,
		ReadOnlyHint:    new(a.ReadOnlyHint),
		DestructiveHint: a.DestructiveHint,
		IdempotentHint:  new(a.IdempotentHint),
		OpenWorldHint:   a.OpenWorldHint,
	}
}

// schema converts an upstream schema, typed as any by the MCP SDK, and renames
// tool references in its property descriptions.
func schema(v any) *jsonschema.Schema {
	s, _ := v.(*jsonschema.Schema)
	if s == nil {
		return nil
	}
	for _, property := range s.Properties {
		property.Description = toolNameReplacer.Replace(property.Description)
	}
	return s
}

// handler calls the named upstream tool with the caller's identity.
// Configuration problems are reported as tool errors, not transport errors, so
// the model can recover (e.g. by telling the user what to configure).
func (ts *Toolset) handler(name string) api.ToolHandlerFunc {
	return func(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
		ctx := params.Context
		b, token, err := ts.getBackend(params)
		if err != nil {
			// An unconfigured toolset is a user configuration state, not a server fault.
			klogutil.FromContext(ctx).V(1).Info("Korrel8r client unavailable", "tool", name, "error", err.Error())
			return api.NewToolCallResult("", err), nil
		}
		binding, ok := k8rmcp.BindTool(b.client, name)
		if !ok {
			// The tool list was produced against a different upstream version.
			return nil, fmt.Errorf("unknown korrel8r tool %q", name)
		}
		ctx = k8rauth.WithToken(ctx, token)
		// Upstream rejects unknown arguments; the instance arguments are used only by resolveURL.
		args := maps.Clone(params.GetArguments())
		delete(args, namespaceParam)
		delete(args, nameParam)
		argsJSON, err := json.Marshal(args)
		if err != nil {
			return nil, fmt.Errorf("marshal korrel8r arguments: %w", err)
		}
		// Upstream reports tool failures in the result, not as an error.
		result, err := binding.Handler(ctx,
			&mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: name, Arguments: argsJSON}})
		if err != nil {
			return nil, err
		}
		rewriteResult(result)
		return convertResult(result)
	}
}

// rewriteResult renames tool references in help results. Results of the other
// tools are cluster data, not guidance, and are passed through unchanged.
func rewriteResult(result *mcp.CallToolResult) {
	if result == nil || result.IsError {
		return
	}
	// Structured content is freshly allocated per call, safe to modify in place.
	// Upstream returns one of these by value or by pointer; accept both so a
	// change of shape cannot silently disable the rewrite.
	switch content := result.StructuredContent.(type) {
	case k8rmcp.HelpResult:
		content.Documentation = toolNameReplacer.Replace(content.Documentation)
		result.StructuredContent = content
	case *k8rmcp.HelpResult:
		content.Documentation = toolNameReplacer.Replace(content.Documentation)
	default:
		return
	}
	// Keep the JSON text in step with the structured content, as upstream does.
	// Upstream text is the sole source of guidance: leave it if it cannot encode.
	if text, err := json.Marshal(result.StructuredContent); err == nil {
		result.Content = []mcp.Content{&mcp.TextContent{Text: string(text)}}
	}
}

// The client and its credential-free transport are shared across callers.
// Each request supplies its own bearer token through its context.
type backend struct {
	key       backendKey
	transport http.RoundTripper // Unwrapped, for closeIdleConnections.
	client    *k8rmcp.Client
	lastUsed  time.Time // Guarded by Toolset.mu.
}

// maxBackends bounds the backends kept, one per distinct endpoint in use.
const maxBackends = 8

// backendKey holds every input that is fixed when a backend is built.
// Options read live on each request (require_tls, max_backend_response_bytes)
// are read from the server config, which is part of the key.
type backendKey struct {
	serverConfig  *config.Config
	url           string
	timeout       time.Duration
	tlsMinVersion string
	cipherSuites  string
	caData        string
	caFile        string
}

// getBackend returns the backend for the resolved endpoint and the caller's
// bearer token. Backends are kept per endpoint and configuration, up to
// maxBackends; an evicted backend's idle connections are closed.
func (ts *Toolset) getBackend(params api.ToolHandlerParams) (*backend, string, error) {
	cfg, err := toolsetConfig(params.Config)
	if err != nil {
		return nil, "", err
	}
	restConfig := params.RESTConfig()
	if restConfig == nil {
		return nil, "", fmt.Errorf("no REST config available")
	}
	rawURL, err := resolveURL(params, cfg)
	if err != nil {
		return nil, "", err
	}
	u, err := parseURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	token, err := auth.ReadToken(params.Context, restConfig, cfg.getAuthMode())
	if err != nil {
		return nil, "", err
	}
	useTLS := u.Scheme == "https"
	if token == "" && cfg.getAuthMode() == auth.AuthModeKubeConfig {
		klogutil.FromContext(params.Context).V(1).Info("Korrel8r kubeconfig auth has no bearer token; client certificates and exec plugins are not forwarded")
	}
	if token != "" && !useTLS {
		klogutil.FromContext(params.Context).V(1).Info("Korrel8r endpoint is not HTTPS; the bearer token is not sent")
	}
	key := backendKey{
		serverConfig:  params.Config,
		url:           strings.TrimRight(u.String(), "/"),
		timeout:       cfg.getTimeout(),
		tlsMinVersion: params.Config.TLSMinVersion.Get(),
		cipherSuites:  strings.Join(params.Config.TLSCipherSuites.Get(), ","),
		caData:        string(restConfig.CAData),
		caFile:        restConfig.CAFile,
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	now := time.Now()
	if b := ts.backends[key]; b != nil {
		b.lastUsed = now
		return b, token, nil
	}
	b, err := newBackend(params.Context, key, restConfig, u, useTLS)
	if err != nil {
		return nil, "", err
	}
	if ts.backends == nil {
		ts.backends = map[backendKey]*backend{}
	}
	if len(ts.backends) >= maxBackends {
		ts.evictLeastRecentlyUsed()
	}
	b.lastUsed = now
	ts.backends[key] = b
	return b, token, nil
}

// evictLeastRecentlyUsed removes the least recently used backend. Caller holds mu.
func (ts *Toolset) evictLeastRecentlyUsed() {
	var oldest *backend
	for _, b := range ts.backends {
		if oldest == nil || b.lastUsed.Before(oldest.lastUsed) {
			oldest = b
		}
	}
	if oldest != nil {
		delete(ts.backends, oldest.key)
		closeIdleConnections(oldest.transport)
	}
}

func newBackend(ctx context.Context, key backendKey, restConfig *rest.Config, endpoint *url.URL, useTLS bool) (*backend, error) {
	// Build a transport without credentials: the kubeconfig auth mode with
	// the bearer token removed keeps only the TLS policy and CA trust.
	noCredentials := rest.CopyConfig(restConfig)
	noCredentials.BearerToken, noCredentials.BearerTokenFile = "", ""
	transport, err := auth.BuildRoundTripper(ctx, key.serverConfig, noCredentials, auth.AuthModeKubeConfig, useTLS, false)
	if err != nil {
		return nil, err
	}
	// As for the other observability backends, bearer tokens are sent only over TLS.
	rt := transport
	if useTLS {
		rt = &credentialsRoundTripper{origin: origin(endpoint), next: k8rauth.Wrap(transport)}
	}
	rt = kubernetes.NewBackendResponseRoundTripper(rt, kubernetes.LiveBackendLimit(key.serverConfig))
	httpClient := auth.NewHTTPClient(rt, key.timeout)
	client := k8rmcp.NewClient(key.url, httpClient)
	// The transport enforces the live max_backend_response_bytes, including
	// "0 = unlimited". Upstream treats 0 as its own 8 MiB default, so disable
	// its limit instead. It reads limit+1 bytes, so MaxInt64 would overflow.
	client.MaxResponseBytes = math.MaxInt64 - 1
	return &backend{key: key, transport: transport, client: client}, nil
}

// credentialsRoundTripper attaches the caller's bearer token, which next reads
// from the request context, only to requests for the configured HTTPS origin.
// The HTTP client strips Authorization on cross-host redirects, but next would
// add it again, so a redirect elsewhere fails rather than leak the token.
type credentialsRoundTripper struct {
	origin string
	next   http.RoundTripper
}

func (t *credentialsRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if k8rauth.ContextToken(req.Context()) != "" && (req.URL == nil || origin(req.URL) != t.origin) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("refusing to send credentials to %s: only %s is trusted", req.URL.Redacted(), t.origin)
	}
	return t.next.RoundTrip(req)
}

// origin returns the normalized scheme://host:port of u.
func origin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// closeIdleConnections closes idle connections of a transport built by
// auth.BuildRoundTripper without credentials: a TLS-enforcing wrapper
// around an *http.Transport.
func closeIdleConnections(rt http.RoundTripper) {
	if t, ok := rt.(*config.TLSEnforcingTransport); ok {
		rt = t.Base
	}
	if c, ok := rt.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// convertResult adapts a Korrel8r MCP SDK result to this server's tool result.
// It preserves structured content, copies text blocks, and turns upstream
// isError results into prefixed errors for the caller. Korrel8r returns only text blocks.
func convertResult(result *mcp.CallToolResult) (*api.ToolCallResult, error) {
	if result == nil {
		return nil, fmt.Errorf("korrel8r returned no result")
	}
	out := &api.ToolCallResult{StructuredContent: result.StructuredContent}
	var message strings.Builder
	for i, content := range result.Content {
		text, ok := content.(*mcp.TextContent)
		if !ok {
			return nil, fmt.Errorf("unsupported korrel8r content type %T", content)
		}
		out.ContentBlocks = append(out.ContentBlocks, api.NewTextToolContent(text.Text))
		if result.IsError {
			if i > 0 {
				message.WriteByte('\n')
			}
			message.WriteString(text.Text)
		}
	}
	if result.IsError {
		errorText := message.String()
		// Upstream REST errors already name korrel8r.
		if !strings.HasPrefix(errorText, "korrel8r") {
			errorText = "korrel8r: " + errorText
		}
		out.Error = errors.New(errorText)
	}
	return out, nil
}
