package logs

import (
	"context"
	"fmt"

	"github.com/BurntSushi/toml"
	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	serverconfig "github.com/containers/kubernetes-mcp-server/pkg/config"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/instrumentation"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/logs/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/openshift"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
)

func init() {
	serverconfig.RegisterToolsetConfig(ToolsetName, logsToolsetParser)
}

type Config struct {
	// AuthMode controls where the bearer token is obtained for authenticating against Loki endpoints.
	// Valid values: "header" (default), "kubeconfig".
	AuthMode auth.AuthMode `toml:"auth_mode,omitempty"`

	// LokiURL is the URL of the Loki API endpoint.
	LokiURL string `toml:"loki_url,omitempty"`

	// Insecure permits HTTP and disables certificate verification when require_tls is false.
	Insecure bool `toml:"insecure,omitempty"`

	// AllowedNamespaces limits discovered queries to the named namespaces.
	// An empty scope authorizes no discovered backends. A standalone wildcard
	// explicitly authorizes all namespaces and emits a configuration warning.
	AllowedNamespaces []string `toml:"allowed_namespaces,omitempty"`

	// UseRoute controls whether to use OpenShift Routes for discovering LokiStack endpoints.
	//
	// When true and Resolver is nil, an OpenShift LogsGatewayResolver is installed
	// automatically during TOML parse and Validate (before handlers run). Prefer
	// setting Resolver directly for custom discovery; UseRoute remains for
	// backward-compatible TOML/flag parsing.
	UseRoute bool `toml:"use_route,omitempty"`

	// Resolver performs cluster-based endpoint discovery (e.g., OpenShift Routes).
	// When nil, in-cluster service DNS is used. Not exposed in TOML; set programmatically
	// or via UseRoute.
	Resolver discovery.GatewayResolver `toml:"-"`

	// ClientMetrics holds HTTP client metrics for instrumenting outbound requests.
	ClientMetrics *instrumentation.ClientMetrics `toml:"-"`
}

var _ serverconfig.ExtendedConfig = (*Config)(nil)
var _ serverconfig.RequireTLSValidator = (*Config)(nil)

var DefaultConfig = &Config{}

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
	if c.LokiURL != "" {
		if err := backend.ValidateConfiguredURL(c.LokiURL); err != nil {
			return fmt.Errorf("loki_url: %w", err)
		}
	}
	if err := backend.ValidateNamespaces(c.AllowedNamespaces); err != nil {
		return err
	}

	if c.AuthMode != "" && c.AuthMode != auth.AuthModeHeader && c.AuthMode != auth.AuthModeKubeConfig {
		return fmt.Errorf("invalid auth_mode: %q (valid options: %q, %q)", c.AuthMode, auth.AuthModeHeader, auth.AuthModeKubeConfig)
	}

	// Install resolver at validation time so programmatic Config{UseRoute: true}
	// is ready before concurrent handlers run (no lazy init in GetConfig).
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

	return serverconfig.ValidateURLRequiresTLS(c.LokiURL, "Loki URL")
}

func (c *Config) backendPolicy(requireTLS bool) backend.Policy {
	return backend.Policy{
		URL:               c.LokiURL,
		AllowedNamespaces: c.AllowedNamespaces,
		AllowInsecure:     c.Insecure && !requireTLS,
	}
}

// applyUseRouteResolver installs the OpenShift gateway resolver when UseRoute is
// set and no Resolver has been provided yet. Call only during config setup
// (parser/Validate), not from concurrent request handlers.
func (c *Config) applyUseRouteResolver() {
	if c == nil || !c.UseRoute || c.Resolver != nil {
		return
	}
	c.Resolver = &openshift.LogsGatewayResolver{}
}

func logsToolsetParser(_ context.Context, primitive toml.Primitive, md toml.MetaData) (serverconfig.ExtendedConfig, error) {
	cfg := Config{}
	if err := md.PrimitiveDecode(primitive, &cfg); err != nil {
		return nil, err
	}

	cfg.applyUseRouteResolver()
	return &cfg, nil
}

func GetConfig(params api.ToolHandlerParams) *Config {
	if cfg, ok := toolcfg.From(params, ToolsetName); ok {
		if logsCfg, ok := cfg.(*Config); ok {
			return logsCfg
		}
	}

	return DefaultConfig
}
