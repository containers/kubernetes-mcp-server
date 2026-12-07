// Package discovery finds Korrel8r Services in a cluster.
package discovery

import (
	"context"
	"fmt"
	"sort"

	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// NameLabel and NameValue identify Korrel8r Services.
const (
	NameLabel = "app.kubernetes.io/name"
	NameValue = "korrel8r"
)

// ServicesGVR is the resource listed by discovery.
var ServicesGVR = schema.GroupVersionResource{Version: "v1", Resource: "services"}

// Instance is a discovered Korrel8r Service and its URL. The JSON names match
// the instance parameters of the korrel8r tools.
type Instance struct {
	Namespace string `json:"korrel8rNamespace" jsonschema:"Namespace of the Korrel8r Service"`
	Name      string `json:"korrel8rName" jsonschema:"Name of the Korrel8r Service"`
	URL       string `json:"url" jsonschema:"URL used to reach the instance"`
}

// EndpointResolver resolves an external URL for a Service, e.g. via an OpenShift
// Route with the same name. A nil EndpointResolver means in-cluster .svc URLs are used.
type EndpointResolver interface {
	ResolveEndpoint(ctx context.Context, client dynamic.Interface, namespace, serviceName string) (string, error)
}

// ListInstances lists Korrel8r Services in all namespaces, sorted by namespace and name.
// A Service is resolved by resolver if possible, otherwise by its .svc DNS name
// when it has exactly one port; Services with neither are skipped. URLs always use https.
func ListInstances(ctx context.Context, client dynamic.Interface, resolver EndpointResolver) ([]Instance, error) {
	if client == nil {
		return nil, fmt.Errorf("kubernetes client is not available")
	}
	list, err := client.Resource(ServicesGVR).Namespace(metav1.NamespaceAll).List(ctx,
		metav1.ListOptions{LabelSelector: NameLabel + "=" + NameValue})
	if err != nil {
		return nil, fmt.Errorf("list korrel8r services: %w", err)
	}
	instances := make([]Instance, 0, len(list.Items))
	for i := range list.Items {
		var svc corev1.Service
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &svc); err != nil {
			return nil, fmt.Errorf("parse service %s/%s: %w", list.Items[i].GetNamespace(), list.Items[i].GetName(), err)
		}
		u := serviceURL(ctx, client, resolver, &svc)
		if u == "" {
			klogutil.FromContext(ctx).V(2).Info("Skipping korrel8r Service without a usable URL: it needs exactly one port or a Route",
				"namespace", svc.Namespace, "service", svc.Name)
			continue
		}
		instances = append(instances, Instance{Namespace: svc.Namespace, Name: svc.Name, URL: u})
	}
	sort.Slice(instances, func(i, j int) bool {
		if instances[i].Namespace != instances[j].Namespace {
			return instances[i].Namespace < instances[j].Namespace
		}
		return instances[i].Name < instances[j].Name
	})
	return instances, nil
}

func serviceURL(ctx context.Context, client dynamic.Interface, resolver EndpointResolver, svc *corev1.Service) string {
	if resolver != nil {
		u, err := resolver.ResolveEndpoint(ctx, client, svc.Namespace, svc.Name)
		if err == nil && u != "" {
			return u
		}
		klogutil.FromContext(ctx).V(4).Info("Korrel8r route not found, falling back to service DNS",
			"namespace", svc.Namespace, "service", svc.Name, "error", err)
	}
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port <= 0 {
		return ""
	}
	return fmt.Sprintf("https://%s.%s.svc:%d", svc.Name, svc.Namespace, svc.Spec.Ports[0].Port)
}
