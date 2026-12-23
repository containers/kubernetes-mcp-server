package kubernetes

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// WithBackendClusterDomain supplies the configured DNS domain for an already
// selected target. Target selection belongs to the caller, not this helper.
func WithBackendClusterDomain(ctx context.Context, cfg *config.Config, target string) context.Context {
	domain := cfg.DefaultClusterDomain.Get()
	if providerCfg, ok := cfg.GetProviderConfig(ResolveProviderStrategy(cfg)); ok {
		if override := providerCfg.GetTargetDomain(target); override != "" {
			domain = override
		}
	}

	return backend.WithClusterDomain(ctx, domain)
}
