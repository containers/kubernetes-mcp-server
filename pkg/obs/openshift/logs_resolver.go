package openshift

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	logsdiscovery "github.com/containers/kubernetes-mcp-server/pkg/obs/logs/discovery"
)

// LogsGatewayResolver implements logs/discovery.GatewayResolver using OpenShift Routes.
type LogsGatewayResolver struct {
	RouteClient
}

var _ logsdiscovery.GatewayResolver = (*LogsGatewayResolver)(nil)

// ResolveGateway discovers a LokiStack gateway reference.
//
// Resolution order:
//  1. Route named stackName
//  2. Route named <stackName>-gateway-http
//  3. Any Route in the namespace whose spec.to.name is <stackName>-gateway-http
//  4. HTTPS service DNS when tenantsMode has the OpenShift prefix
//  5. HTTP service DNS otherwise
//
// The reference includes /api/logs/v1 when a route or OpenShift tenants mode is active.
func (r *LogsGatewayResolver) ResolveGateway(ctx context.Context, client dynamic.Interface, namespace, stackName, tenantsMode string) (backend.Reference, error) {
	gatewaySvcName := fmt.Sprintf("%s-gateway-http", stackName)

	for _, routeName := range []string{stackName, gatewaySvcName} {
		host, err := r.GetRouteHost(ctx, client, namespace, routeName)
		if err == nil {
			return &backend.RouteRef{Namespace: namespace, Host: host, BasePath: "/api/logs/v1"}, nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("failed to look up route %s/%s: %w", namespace, routeName, err)
		}
	}

	if host, err := r.FindRouteByTargetService(ctx, client, namespace, gatewaySvcName); err == nil {
		return &backend.RouteRef{Namespace: namespace, Host: host, BasePath: "/api/logs/v1"}, nil
	} else {
		klogutil.FromContext(ctx).V(4).Info("No route found by target service, falling back to service DNS", "namespace", namespace, "service", gatewaySvcName, "error", err)
	}

	return logsdiscovery.GatewayService(namespace, stackName, tenantsMode), nil
}
