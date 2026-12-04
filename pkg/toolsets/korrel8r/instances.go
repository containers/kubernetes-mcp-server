package korrel8r

import (
	"errors"
	"fmt"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/tools"
	"github.com/google/jsonschema-go/jsonschema"
)

type instancesOutput struct {
	Instances []discovery.Instance `json:"instances" jsonschema:"Korrel8r instances in the cluster"`
	Selected  *discovery.Instance  `json:"selected,omitempty" jsonschema:"Instance used by korrel8r tools in this session, if any"`
}

var instancesOutputSchema = tools.MustSchema[instancesOutput]()

// Returned to clients that call korrel8r_instances from a tool list fetched
// before a configuration reload made it unavailable.
var (
	errURLConfigured = errors.New("korrel8r: instance is fixed by server configuration (url)")
	errStateless     = errors.New("korrel8r: instance selection is not available in stateless mode")
)

func (ts *Toolset) instancesTool() api.ServerTool {
	return api.ServerTool{
		Tool: api.Tool{
			Name:        instancesToolName,
			Description: "List Korrel8r instances in the cluster and show which one this session uses. Pass namespace and name to select an instance for all korrel8r tools in this session. Call this when a korrel8r tool reports that no instance is selected.",
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"namespace": {Type: "string", Description: "Namespace of the Korrel8r instance to select. Requires name."},
					"name":      {Type: "string", Description: "Name of the Korrel8r instance to select. Requires namespace."},
				},
			},
			OutputSchema: instancesOutputSchema,
			Annotations: api.ToolAnnotations{
				Title: "Korrel8r: list and select instances",
				// Selecting changes only server-side session state, never the cluster,
				// so read-only servers must still offer it.
				ReadOnlyHint:    new(true),
				DestructiveHint: new(false),
				IdempotentHint:  new(true),
				OpenWorldHint:   new(true),
			},
		},
		RBAC:         rbacKorrel8rDiscovery(),
		ClusterAware: new(false),
		Handler:      ts.instancesHandler,
	}
}

func (ts *Toolset) instancesHandler(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	cfg, err := getConfig(params)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	if cfg.URL != "" {
		return api.NewToolCallResult("", errURLConfigured), nil
	}
	if stateless(params.Config) {
		return api.NewToolCallResult("", errStateless), nil
	}
	p := api.WrapParams(params)
	namespace, name := p.OptionalString("namespace", ""), p.OptionalString("name", "")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("korrel8r: %w", err)), nil
	}
	if (namespace == "") != (name == "") {
		return api.NewToolCallResult("", errors.New("korrel8r: namespace and name must be provided together")), nil
	}
	instances, err := discovery.ListInstances(params.Context, params.DynamicClient(), cfg.Resolver)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("korrel8r: %w", err)), nil
	}
	session := sessionID(params.Context)
	if namespace != "" {
		inst, ok := findInstance(instances, namespace, name)
		if !ok {
			return api.NewToolCallResult("", fmt.Errorf("korrel8r: instance %s/%s not found; available instances:\n%s",
				namespace, name, instanceList(instances))), nil
		}
		ts.choices.set(session, inst)
	}
	out := instancesOutput{Instances: instances}
	if inst, ok := ts.choices.get(session); ok {
		out.Selected = &inst
	} else if len(instances) == 1 {
		out.Selected = &instances[0]
	}
	return api.NewToolCallResultStructured(out, nil), nil
}

func findInstance(instances []discovery.Instance, namespace, name string) (discovery.Instance, bool) {
	for _, i := range instances {
		if i.Namespace == namespace && i.Name == name {
			return i, true
		}
	}
	return discovery.Instance{}, false
}
