package metrics

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"k8s.io/client-go/dynamic"
)

// BackendResolver identifies metrics infrastructure backends for policy authorization.
// Implementations may use OpenShift Routes, Ingress, or other mechanisms.
// A nil BackendResolver is valid; callers fall back to environment variables or defaults.
type BackendResolver interface {
	ResolveMetricsBackend(ctx context.Context, client dynamic.Interface, backend string) (backend.Reference, error)
	ResolveAlertmanager(ctx context.Context, client dynamic.Interface) (backend.Reference, error)
}
