package traces

import (
	"context"
	"sync"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets"
)

const ToolsetName = "observability/traces"

var defaultConfigValidation sync.Once

// Toolset implements the observability toolset for Tempo.
type Toolset struct{}

var _ api.Toolset = (*Toolset)(nil)

// GetName returns the name of the toolset.
func (t *Toolset) GetName() string {
	return ToolsetName
}

// GetDescription returns a human-readable description of the toolset.
func (t *Toolset) GetDescription() string {
	return "Distributed tracing tools for discovering Tempo instances, searching and retrieving traces, and exploring trace attributes."
}

// GetTools returns all tools provided by this toolset.
func (t *Toolset) GetTools(ctx context.Context, toolsetContext api.ToolsetContext) []api.ServerTool {
	if toolsetContext.Config != nil {
		params := api.ToolHandlerParams{Context: ctx, Config: toolsetContext.Config}
		if _, configured := toolcfg.From(params, ToolsetName); !configured {
			defaultConfigValidation.Do(func() {
				if err := getToolsetConfig(params).ValidateWithContext(ctx); err != nil {
					klogutil.FromContext(ctx).Error(err, "failed to validate default traces toolset config")
				}
			})
		}
	}
	return []api.ServerTool{
		initListInstances(toolsetContext.Inspector),
		initGetTraceByID(toolsetContext.Inspector),
		initSearchTraces(toolsetContext.Inspector),
		initSearchTags(toolsetContext.Inspector),
		initSearchTagValues(toolsetContext.Inspector),
	}
}

// GetPrompts returns prompts provided by this toolset.
func (t *Toolset) GetPrompts(_ context.Context, _ api.ToolsetContext) []api.ServerPrompt {
	// Currently, prompts are not supported through this toolset
	// The workflow instructions are embedded in the tool descriptions
	return nil
}

// GetResources returns resources provided by this toolset.
func (t *Toolset) GetResources(_ context.Context, _ api.ToolsetContext) []api.ServerResource {
	return nil
}

// GetResourceTemplates returns resource templates provided by this toolset.
func (t *Toolset) GetResourceTemplates(_ context.Context, _ api.ToolsetContext) []api.ServerResourceTemplate {
	return nil
}

func init() {
	toolsets.Register(&Toolset{})
}
