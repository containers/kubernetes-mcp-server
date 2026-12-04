package openshift

import (
	"context"

	"k8s.io/client-go/dynamic"

	korrel8rdiscovery "github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
)

// Korrel8rResolver implements korrel8r/discovery.EndpointResolver using OpenShift Routes.
type Korrel8rResolver struct {
	RouteClient
}

var _ korrel8rdiscovery.EndpointResolver = (*Korrel8rResolver)(nil)

// ResolveEndpoint returns https://<host> of the Route named after the Service,
// or else of any Route in the namespace whose spec.to.name is the Service.
func (r *Korrel8rResolver) ResolveEndpoint(ctx context.Context, client dynamic.Interface, namespace, serviceName string) (string, error) {
	host, err := r.GetRouteHost(ctx, client, namespace, serviceName)
	if err != nil {
		host, err = r.FindRouteByTargetService(ctx, client, namespace, serviceName)
		if err != nil {
			return "", err
		}
	}
	return "https://" + host, nil
}
