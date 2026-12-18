package traces

import (
	"context"
	"fmt"

	"github.com/BurntSushi/toml"
	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	serverconfig "github.com/containers/kubernetes-mcp-server/pkg/config"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/instrumentation"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/openshift"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/traces/discovery"
)

func init() {
	serverconfig.RegisterToolsetConfig(ToolsetName, tempoToolsetParser)
}

type Config struct {
	// AuthMode controls where the bearer token is obtained for authenticating against Tempo endpoints.
	// Valid values: "header" (default), "kubeconfig".
	AuthMode auth.AuthMode `toml:"auth_mode,omitempty"`

	// Insecure permits HTTP and unverified HTTPS when require_tls is disabled.
	Insecure bool `toml:"insecure,omitempty"`

	// TempoURL is the URL of the Tempo API endpoint.
	// When set, it is used directly instead of discovering Tempo instances via Kubernetes.
	TempoURL string `toml:"tempo_url,omitempty"`

	// AllowedNamespaces limits discovered queries to the named namespaces.
	// Empty permits no discovered queries. A standalone "*" or "**" trusts all namespaces.
	AllowedNamespaces []string `toml:"allowed_namespaces,omitempty"`

	// UseRoute controls whether to use OpenShift Routes for discovering Tempo endpoints.
	//
	// When true and Resolver is nil, an OpenShift RouteClient is installed
	// automatically during TOML parse and Validate (before handlers run). Prefer
	// setting Resolver directly for custom discovery; UseRoute remains for
	// backward-compatible TOML/flag parsing.
	UseRoute bool `toml:"use_route,omitempty"`

	// Resolver performs cluster-based endpoint discovery (e.g., OpenShift Routes).
	// When nil, plain service DNS is used. Not exposed in TOML; set programmatically
	// or via UseRoute.
	Resolver discovery.EndpointResolver `toml:"-"`

	// ClientMetrics holds HTTP client metrics for instrumenting outbound requests.
	ClientMetrics *instrumentation.ClientMetrics `toml:"-"`
}

var _ serverconfig.ExtendedConfig = (*Config)(nil)
var _ serverconfig.RequireTLSValidator = (*Config)(nil)

var defaultConfig = &Config{}

func (c *Config) Validate() error {
	return c.validate()
}

// ValidateWithContext validates the config and logs any wildcard namespace warning.
func (c *Config) ValidateWithContext(ctx context.Context) error {
	if err := c.validate(); err != nil {
		return err
	}

	backend.WarnWildcardNamespaces(ctx, ToolsetName, c.AllowedNamespaces)
	return nil
}

func (c *Config) validate() error {
	if c.TempoURL != "" {
		if err := backend.ValidateConfiguredURL(c.TempoURL); err != nil {
			return fmt.Errorf("tempo_url: %w", err)
		}
	}
	if err := backend.ValidateNamespaces(c.AllowedNamespaces); err != nil {
		return err
	}

	if c.AuthMode != "" && c.AuthMode != auth.AuthModeHeader && c.AuthMode != auth.AuthModeKubeConfig {
		return fmt.Errorf("invalid auth_mode: %q (valid options: %q, %q)", c.AuthMode, auth.AuthModeHeader, auth.AuthModeKubeConfig)
	}

	// Install resolver at validation time so programmatic Config{UseRoute: true}
	// is ready before concurrent handlers run (no lazy init in getToolsetConfig).
	c.applyUseRouteResolver()
	return nil
}

func (c *Config) GetAuthMode() auth.AuthMode {
	if c.AuthMode == "" {
		return auth.AuthModeHeader
	}
	return c.AuthMode
}

func (c *Config) ValidateRequireTLS(requireTLS bool) error {
	if !requireTLS {
		return nil
	}

	if c.Insecure {
		return fmt.Errorf("insecure is not allowed when require_tls is enabled")
	}

	return serverconfig.ValidateURLRequiresTLS(c.TempoURL, "Tempo URL")
}

func (c *Config) backendPolicy(requireTLS bool) backend.Policy {
	return backend.Policy{
		URL:               c.TempoURL,
		AllowedNamespaces: c.AllowedNamespaces,
		AllowInsecure:     c.Insecure && !requireTLS,
	}
}

// applyUseRouteResolver installs the OpenShift route resolver when UseRoute is
// set and no Resolver has been provided yet. Call only during config setup
// (parser/Validate), not from concurrent request handlers.
func (c *Config) applyUseRouteResolver() {
	if c == nil || !c.UseRoute || c.Resolver != nil {
		return
	}
	c.Resolver = &openshift.RouteClient{}
}

func tempoToolsetParser(_ context.Context, primitive toml.Primitive, md toml.MetaData) (serverconfig.ExtendedConfig, error) {
	cfg := Config{}
	if err := md.PrimitiveDecode(primitive, &cfg); err != nil {
		return nil, err
	}

	cfg.applyUseRouteResolver()
	return &cfg, nil
}

func getToolsetConfig(params api.ToolHandlerParams) *Config {
	if cfg, ok := toolcfg.From(params, ToolsetName); ok {
		if tempoCfg, ok := cfg.(*Config); ok {
			return tempoCfg
		}
	}

	// Return default config if not found
	return defaultConfig
}
