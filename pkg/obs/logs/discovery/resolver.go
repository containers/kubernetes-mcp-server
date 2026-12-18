package discovery

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"k8s.io/client-go/dynamic"
)

// GatewayResolver discovers LokiStack gateway references.
// Implementations may use OpenShift Routes, Ingress, or other mechanisms.
// A nil GatewayResolver is valid; callers fall back to in-cluster service DNS.
type GatewayResolver interface {
	ResolveGateway(ctx context.Context, client dynamic.Interface, namespace, stackName, tenantsMode string) (backend.Reference, error)
}
