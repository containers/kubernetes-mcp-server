package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/confirmation"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/mcplog" //nolint:staticcheck // MCP logging deprecated (SEP-2577)
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/utils/ptr"
)

func ServerToolToGoSdkTool(s *Server, tool api.ServerTool) (*mcp.Tool, mcp.ToolHandler, error) {
	// Validate the input schema upfront to mirror the SDK's AddTool panic
	// surface. This keeps applyToolsets' two-phase model panic-free at commit
	// time even if a misconfigured tool slips through the toolset boundary.
	inputSchema := tool.Tool.InputSchema
	if inputSchema == nil {
		return nil, nil, fmt.Errorf("tool %q: missing input schema", tool.Tool.Name)
	}
	if inputSchema.Type != "object" {
		return nil, nil, fmt.Errorf("tool %q: input schema must have type %q (got %q)", tool.Tool.Name, "object", inputSchema.Type)
	}
	// Ensure InputSchema.Properties is initialized for OpenAI API compatibility
	// https://github.com/containers/kubernetes-mcp-server/issues/717
	if inputSchema.Properties == nil {
		inputSchema.Properties = make(map[string]*jsonschema.Schema)
	}

	meta := tool.Tool.Meta
	if _, exists := meta[api.RBACMetadataKey]; exists {
		return nil, nil, fmt.Errorf("tool %q: %q metadata must be declared through ServerTool.RBAC", tool.Tool.Name, api.RBACMetadataKey)
	}

	if tool.RBAC != nil {
		if err := tool.RBAC.Validate(); err != nil {
			return nil, nil, fmt.Errorf("tool %q: invalid RBAC metadata: %w", tool.Tool.Name, err)
		}
		meta = maps.Clone(meta)
		if meta == nil {
			meta = make(map[string]any)
		}
		meta[api.RBACMetadataKey] = tool.RBAC
	}

	goSdkTool := &mcp.Tool{
		Name:        tool.Tool.Name,
		Description: tool.Tool.Description,
		Title:       tool.Tool.Annotations.Title,
		Meta:        mcp.Meta(meta),
		Annotations: &mcp.ToolAnnotations{
			Title:           tool.Tool.Annotations.Title,
			ReadOnlyHint:    ptr.Deref(tool.Tool.Annotations.ReadOnlyHint, false),
			DestructiveHint: tool.Tool.Annotations.DestructiveHint,
			IdempotentHint:  ptr.Deref(tool.Tool.Annotations.IdempotentHint, false),
			OpenWorldHint:   tool.Tool.Annotations.OpenWorldHint,
		},
		InputSchema: inputSchema,
	}
	// A nil *jsonschema.Schema assigned to an "any" field (goSdkTool.OutputSchema)
	// becomes a typed nil (non-nil interface), triggering a panic in AddTool.
	// Therefore, only assign this field when non-nil.
	//
	// Unlike InputSchema above, Properties is intentionally left untouched: the
	// Properties initialization there is an OpenAI-input-specific workaround
	// (#717), whereas the output schema is advertised to MCP clients rather than
	// sent as OpenAI function parameters, so it needs no equivalent.
	outputSchema := tool.Tool.OutputSchema
	if outputSchema != nil {
		if outputSchema.Type != "object" {
			return nil, nil, fmt.Errorf("tool %q: output schema must have type %q (got %q)", tool.Tool.Name, "object", outputSchema.Type)
		}
		goSdkTool.OutputSchema = outputSchema
	}
	goSdkHandler := func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		toolCallRequest, err := GoSdkToolCallRequestToToolCallRequest(request)
		if err != nil {
			return nil, fmt.Errorf("%v for tool %s", err, tool.Tool.Name)
		}
		// Snapshot the live configuration once so a concurrent reload
		// can't split Config and ListOutput across two configs.
		cfg := s.configuration.Load()
		// Check confirmation rules before executing the tool
		if confirmErr := confirmation.CheckToolRules(
			ctx, cfg.ConfirmationRules.Get(), cfg.ConfirmationFallback.Get(), &sessionElicitor{},
			tool.Tool.Name, tool.Tool.Annotations.DestructiveHint,
		); confirmErr != nil {
			return NewTextResult("", confirmErr), nil
		}

		limit := cfg.MaxResultBytes.Get()
		ctx = api.WithResultBudget(ctx, limit)

		// get the correct derived Kubernetes client for the target specified in the request
		cluster := toolCallRequest.GetString(s.p.GetTargetParameterName(), s.p.GetDefaultTarget())
		domain := cfg.DefaultClusterDomain.Get()
		if providerCfg, ok := cfg.GetProviderConfig(kubernetes.ResolveProviderStrategy(cfg.Config)); ok {
			if override := providerCfg.GetTargetDomain(cluster); override != "" {
				domain = override
			}
		}
		ctx = backend.WithClusterDomain(ctx, domain)
		params, err := newHandlerParams(s, ctx, cfg, api.ToolCallRequest(toolCallRequest), cluster)
		if err != nil {
			if errors.Is(err, kubernetes.ErrUnknownTarget) {
				return NewTextResult("", fmt.Errorf("target %q: %w", cluster, err)), nil
			}
			return nil, err
		}

		result, err := tool.Handler(api.ToolHandlerParams(params))
		if err != nil {
			return nil, err
		}
		if result.Error != nil {
			mcplog.HandleK8sError(ctx, result.Error, tool.Tool.Name)
		}
		if err := rejectOversizedToolResult(limit, result); err != nil {
			return nil, err
		}
		// If result has multi-content blocks, use the multi-content converter;
		// otherwise fall back to legacy Content field.
		if len(result.ContentBlocks) > 0 {
			return NewMultiContentResult(result.ContentBlocks, result.StructuredContent, result.Error), nil
		}
		callResult := NewStructuredResult(result.Content, result.StructuredContent, result.Error)
		if result.Error != nil && result.StructuredContent != nil {
			// Keep text + isError for compatibility, and expose the structured error (e.g. Kubernetes Status).
			callResult.StructuredContent = ensureStructuredObject(result.StructuredContent)
		}
		return callResult, nil
	}
	return goSdkTool, goSdkHandler, nil
}

type ToolCallRequest struct {
	Name      string
	arguments map[string]any
}

var _ api.ToolCallRequest = (*ToolCallRequest)(nil)

func GoSdkToolCallRequestToToolCallRequest(request *mcp.CallToolRequest) (*ToolCallRequest, error) {
	toolCallParams, ok := request.GetParams().(*mcp.CallToolParamsRaw)
	if !ok {
		return nil, errors.New("invalid tool call parameters for tool call request")
	}
	return GoSdkToolCallParamsToToolCallRequest(toolCallParams)
}

func GoSdkToolCallParamsToToolCallRequest(toolCallParams *mcp.CallToolParamsRaw) (*ToolCallRequest, error) {
	var arguments map[string]any
	if len(toolCallParams.Arguments) > 0 {
		if err := json.Unmarshal(toolCallParams.Arguments, &arguments); err != nil {
			return nil, fmt.Errorf("failed to unmarshal tool call arguments: %w", err)
		}
	}
	return &ToolCallRequest{
		Name:      toolCallParams.Name,
		arguments: arguments,
	}, nil
}

func (ToolCallRequest *ToolCallRequest) GetArguments() map[string]any {
	return ToolCallRequest.arguments
}

func (ToolCallRequest *ToolCallRequest) GetString(key, defaultValue string) string {
	if value, ok := ToolCallRequest.arguments[key]; ok {
		if strValue, ok := value.(string); ok {
			return strValue
		}
	}
	return defaultValue
}
