package korrel8r

import (
	"errors"
	"fmt"
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
)

// configHint names the option that fixes the endpoint.
var configHint = fmt.Sprintf("set [toolset_configs.%q].url", ToolsetName)

// toolsetConfig returns the Korrel8r configuration in c. A missing
// configuration means discovery with default settings.
func toolsetConfig(c *config.Config) (*Config, error) {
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

func getConfig(params api.ToolHandlerParams) (*Config, error) {
	if params.Config == nil {
		return nil, errors.New("no server config available")
	}
	return toolsetConfig(params.Config)
}

// urlConfigured reports whether c sets a Korrel8r url.
func urlConfigured(c *config.Config) bool {
	if c == nil {
		return false
	}
	cfg, err := toolsetConfig(c)
	return err == nil && cfg.URL != ""
}

// stateless reports whether the server runs without MCP sessions, in which
// case there is nothing to attach a selection to.
func stateless(c *config.Config) bool { return c != nil && c.Stateless.Get() }

// resolveURL returns the backend URL for this call: the configured url, this
// session's choice, or the single discovered instance. Discovery runs on every
// call so changes in the cluster are noticed immediately.
func (ts *Toolset) resolveURL(params api.ToolHandlerParams, cfg *Config) (string, error) {
	if cfg.URL != "" {
		return cfg.URL, nil
	}
	if inst, ok := ts.choices.get(sessionID(params.Context)); ok {
		return inst.URL, nil
	}
	instances, err := discovery.ListInstances(params.Context, params.DynamicClient(), cfg.Resolver)
	if err != nil {
		return "", fmt.Errorf("korrel8r: %w", err)
	}
	if len(instances) == 1 {
		return instances[0].URL, nil
	}
	return "", selectionError(instances, !stateless(params.Config))
}

// selectionError explains why no instance could be selected automatically.
// canSelect is false when korrel8r_instances is not offered (stateless mode).
func selectionError(instances []discovery.Instance, canSelect bool) error {
	switch {
	case len(instances) == 0:
		return fmt.Errorf("korrel8r: no usable korrel8r Service found (label %s=%s, with exactly one port or, with use_route, an OpenShift Route); %s",
			discovery.NameLabel, discovery.NameValue, configHint)
	case !canSelect:
		return fmt.Errorf("korrel8r: %d korrel8r instances found and none can be selected in stateless mode; %s:\n%s",
			len(instances), configHint, instanceList(instances))
	default:
		return fmt.Errorf("korrel8r: %d korrel8r instances found and none is selected for this session. Call %s with namespace and name to select one:\n%s",
			len(instances), instancesToolName, instanceList(instances))
	}
}

// instanceList formats instances one per line, for error messages.
func instanceList(instances []discovery.Instance) string {
	if len(instances) == 0 {
		return "  (none)"
	}
	var b strings.Builder
	for _, i := range instances {
		fmt.Fprintf(&b, "  %s/%s  %s\n", i.Namespace, i.Name, i.URL)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// instancesToolName lists and selects Korrel8r instances.
const instancesToolName = toolPrefix + "instances"
