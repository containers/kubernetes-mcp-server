package openshift

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"k8s.io/client-go/dynamic"

	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/metrics"
)

// MetricsRouteResolver implements metrics.BackendResolver using OpenShift Routes
// in the openshift-monitoring namespace.
type MetricsRouteResolver struct {
	RouteClient
}

var _ metrics.BackendResolver = (*MetricsRouteResolver)(nil)

// ResolveMetricsBackend identifies the metrics backend in openshift-monitoring.
// backend "thanos" tries Thanos first then falls back to Prometheus; "prometheus" is strict.
func (r *MetricsRouteResolver) ResolveMetricsBackend(ctx context.Context, client dynamic.Interface, name string) (backend.Reference, error) {
	if name == "prometheus" {
		return r.ResolveEndpoint(ctx, client, MonitoringNamespace, PrometheusRouteName)
	}
	ref, err := r.ResolveEndpoint(ctx, client, MonitoringNamespace, ThanosQuerierRouteName)
	if err == nil {
		return ref, nil
	}
	klogutil.FromContext(ctx).Info("Thanos route not found, falling back to prometheus", "error", err)
	return r.ResolveEndpoint(ctx, client, MonitoringNamespace, PrometheusRouteName)
}

func (r *MetricsRouteResolver) ResolveAlertmanager(ctx context.Context, client dynamic.Interface) (backend.Reference, error) {
	return r.ResolveEndpoint(ctx, client, MonitoringNamespace, AlertmanagerRouteName)
}
