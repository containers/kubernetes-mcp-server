package logs

import (
	"context"
	"sync"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets"
)

const ToolsetName = "observability/logs"

var defaultConfigValidation sync.Once

// Toolset implements the observability toolset for Loki.
type Toolset struct{}

var _ api.Toolset = (*Toolset)(nil)

func (t *Toolset) GetName() string {
	return ToolsetName
}

func (t *Toolset) GetDescription() string {
	return "Toolset for querying Loki logs"
}

func (t *Toolset) GetTools(ctx context.Context, toolsetContext api.ToolsetContext) []api.ServerTool {
	if toolsetContext.Config != nil {
		params := api.ToolHandlerParams{Context: ctx, Config: toolsetContext.Config}
		if _, configured := toolcfg.From(params, ToolsetName); !configured {
			defaultConfigValidation.Do(func() {
				if err := GetConfig(params).ValidateWithContext(ctx); err != nil {
					klogutil.FromContext(ctx).Error(err, "failed to validate default logs toolset config")
				}
			})
		}
	}
	return []api.ServerTool{
		initListInstances(toolsetContext.Inspector),
		initLabelNames(toolsetContext.Inspector),
		initLabelValues(toolsetContext.Inspector),
		initQueryRange(toolsetContext.Inspector),
	}
}

func (t *Toolset) GetPrompts(_ context.Context, _ api.ToolsetContext) []api.ServerPrompt {
	return initGuestInvestigationPrompts()
}

func (t *Toolset) GetResources(_ context.Context, _ api.ToolsetContext) []api.ServerResource {
	return nil
}

func (t *Toolset) GetResourceTemplates(_ context.Context, _ api.ToolsetContext) []api.ServerResourceTemplate {
	return nil
}

func init() {
	toolsets.Register(&Toolset{})
}
