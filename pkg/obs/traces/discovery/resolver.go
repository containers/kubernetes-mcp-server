package discovery

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"k8s.io/client-go/dynamic"
)

// EndpointResolver resolves Route references for named service endpoints.
// A nil EndpointResolver is valid; callers fall back to service DNS.
type EndpointResolver interface {
	ResolveEndpoint(ctx context.Context, client dynamic.Interface, namespace, routeName string) (*backend.RouteRef, error)
}
