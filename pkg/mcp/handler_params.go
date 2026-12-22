package mcp

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
)

// withClusterDomain supplies trusted DNS settings for the selected Kubernetes
// target to backend resolution, including when the target is implicit.
func (s *Server) withClusterDomain(ctx context.Context, cfg *Configuration, cluster string) context.Context {
	if cluster == "" {
		cluster = s.p.GetDefaultTarget()
	}

	return kubernetes.WithBackendClusterDomain(ctx, cfg.Config, cluster)
}

func newHandlerParams[T any](s *Server, ctx context.Context, cfg *Configuration, request T, cluster string) (api.HandlerParams[T], error) {
	ctx = s.withClusterDomain(ctx, cfg, cluster)
	k8s, err := s.p.GetDerivedKubernetes(ctx, cluster)
	if err != nil {
		return api.HandlerParams[T]{}, err
	}
	return api.HandlerParams[T]{
		Context:          ctx,
		Config:           cfg.Config,
		KubernetesClient: k8s,
		Request:          request,
		ListOutput:       cfg.ListOutput(),
		Elicitor:         &sessionElicitor{},
	}, nil
}
