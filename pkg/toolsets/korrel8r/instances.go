package korrel8r

// Instance selection: without a configured url, every upstream tool takes
// korrel8rNamespace and korrel8rName arguments naming a discovered Korrel8r
// instance, and korrel8r_list_instances lists the valid values.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/tools"
	"github.com/google/jsonschema-go/jsonschema"
)

// Instance parameters added to every upstream tool. They are resolved locally
// to a backend URL and never forwarded to Korrel8r.
const (
	namespaceParam = "korrel8rNamespace"
	nameParam      = "korrel8rName"
)

const listInstancesToolName = toolPrefix + "list_instances"

// addInstanceParams adds the instance parameters to an upstream input schema.
func addInstanceParams(s *jsonschema.Schema) {
	if s.Properties == nil {
		s.Properties = map[string]*jsonschema.Schema{}
	}
	for _, param := range []string{namespaceParam, nameParam} {
		if _, exists := s.Properties[param]; exists {
			panic("upstream korrel8r tool already has parameter " + param)
		}
	}
	const hint = " Use " + listInstancesToolName + " to discover valid values. Optional when there is only one instance."
	s.Properties[namespaceParam] = &jsonschema.Schema{Type: "string", Description: "Kubernetes namespace of the Korrel8r instance." + hint}
	s.Properties[nameParam] = &jsonschema.Schema{Type: "string", Description: "Name of the Korrel8r instance." + hint}
}

// resolveURL returns the backend URL for this call: the configured url, the
// discovered instance named by the instance arguments, or else the only
// discovered instance. Discovery runs on every call, so changes in the cluster
// are noticed immediately. With a configured url the instance parameters are
// not offered; instance arguments from a tool list fetched before a
// configuration reload are ignored.
func resolveURL(params api.ToolHandlerParams, cfg *Config) (string, error) {
	if cfg.URL != "" {
		return cfg.URL, nil
	}
	p := api.WrapParams(params)
	namespace, name := p.OptionalString(namespaceParam, ""), p.OptionalString(nameParam, "")
	if err := p.Err(); err != nil {
		return "", fmt.Errorf("korrel8r: %w", err)
	}
	if (namespace == "") != (name == "") {
		return "", fmt.Errorf("korrel8r: %s and %s must be provided together", namespaceParam, nameParam)
	}
	instances, err := discovery.ListInstances(params.Context, params.DynamicClient(), cfg.Resolver)
	if err != nil {
		return "", fmt.Errorf("korrel8r: %w", err)
	}
	if namespace == "" {
		if len(instances) == 1 {
			return instances[0].URL, nil
		}
		return "", selectionError(instances)
	}
	i := slices.IndexFunc(instances, func(i discovery.Instance) bool { return i.Namespace == namespace && i.Name == name })
	if i < 0 {
		return "", fmt.Errorf("korrel8r: instance %s/%s not found; available instances:\n%s",
			namespace, name, instanceList(instances))
	}
	return instances[i].URL, nil
}

// selectionError explains why no instance could be selected automatically.
func selectionError(instances []discovery.Instance) error {
	if len(instances) == 0 {
		return fmt.Errorf("korrel8r: no usable korrel8r Service found (label %s=%s, with exactly one port or, with use_route, an OpenShift Route); %s",
			discovery.NameLabel, discovery.NameValue, configHint)
	}
	return fmt.Errorf("korrel8r: %d korrel8r instances found; pass %s and %s to choose one (see %s):\n%s",
		len(instances), namespaceParam, nameParam, listInstancesToolName, instanceList(instances))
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

type listInstancesOutput struct {
	Instances []discovery.Instance `json:"instances" jsonschema:"Korrel8r instances in the cluster"`
}

var listInstancesOutputSchema = tools.MustSchema[listInstancesOutput]()

// errURLConfigured is returned to clients that call korrel8r_list_instances
// from a tool list fetched before a configuration reload set url.
var errURLConfigured = errors.New("korrel8r: instance is fixed by server configuration (url)")

func listInstancesTool() api.ServerTool {
	return api.ServerTool{
		Tool: api.Tool{
			Name: listInstancesToolName,
			Description: "List Korrel8r instances available in the Kubernetes cluster.\n" +
				"When there is more than one, pass the returned " + namespaceParam + " and " + nameParam + " to other Korrel8r tools.",
			InputSchema:  &jsonschema.Schema{Type: "object"},
			OutputSchema: listInstancesOutputSchema,
			Annotations: api.ToolAnnotations{
				Title:           "Korrel8r: list instances",
				ReadOnlyHint:    new(true),
				DestructiveHint: new(false),
				IdempotentHint:  new(true),
				OpenWorldHint:   new(true),
			},
		},
		RBAC:         rbacKorrel8rDiscovery(),
		ClusterAware: new(false),
		Handler:      listInstancesHandler,
	}
}

func listInstancesHandler(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	cfg, err := toolsetConfig(params.Config)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	if cfg.URL != "" {
		return api.NewToolCallResult("", errURLConfigured), nil
	}
	instances, err := discovery.ListInstances(params.Context, params.DynamicClient(), cfg.Resolver)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("korrel8r: %w", err)), nil
	}
	return api.NewToolCallResultStructured(listInstancesOutput{Instances: instances}, nil), nil
}
