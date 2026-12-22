package discovery

import (
	"context"
	"fmt"
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

// OpenShiftTenantModePrefix marks LokiStack tenants modes that use the
// HTTPS gateway path (/api/logs/v1), e.g. "openshift-network".
const OpenShiftTenantModePrefix = "openshift-"

type LokiInstance struct {
	Namespace string `json:"lokiNamespace"`
	Name      string `json:"lokiName"`
	Status    string `json:"status"`
	backend   backend.Reference
}

// ListInstances lists Loki instances cluster-wide.
func ListInstances(ctx context.Context, k8sClient dynamic.Interface, resolver GatewayResolver) ([]LokiInstance, error) {
	return ListInstancesInNamespace(ctx, k8sClient, resolver, metav1.NamespaceAll)
}

// ListInstancesInNamespace lists Loki instances in the specified namespace.
// An empty namespace selects all namespaces. A nil resolver uses Service DNS.
func ListInstancesInNamespace(ctx context.Context, k8sClient dynamic.Interface, resolver GatewayResolver, namespace string) ([]LokiInstance, error) {
	if k8sClient == nil {
		return nil, fmt.Errorf("kubernetes dynamic client is not available")
	}

	list, err := k8sClient.Resource(lokiStackGVR).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list LokiStacks: %w", err)
	}

	instances := make([]LokiInstance, 0, len(list.Items))
	for _, item := range list.Items {
		var stack LokiStack
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(item.Object, &stack); err != nil {
			return nil, fmt.Errorf("failed to parse LokiStack: %w", err)
		}

		ref, err := resolveGateway(ctx, k8sClient, resolver, &stack)
		if err != nil {
			return nil, err
		}

		instances = append(instances, LokiInstance{
			Namespace: stack.Namespace,
			Name:      stack.Name,
			Status:    getStatusFromConditions(stack.Status.Conditions),
			backend:   ref,
		})
	}

	return instances, nil
}

func FindInstanceByName(instances []LokiInstance, namespace, name string) (LokiInstance, error) {
	for _, instance := range instances {
		if instance.Namespace == namespace && instance.Name == name {
			return instance, nil
		}
	}
	return LokiInstance{}, fmt.Errorf("LokiStack %s/%s not found", namespace, name)
}

func resolveGateway(ctx context.Context, client dynamic.Interface, resolver GatewayResolver, stack *LokiStack) (backend.Reference, error) {
	mode := ""
	if stack.Spec.Tenants != nil {
		mode = stack.Spec.Tenants.Mode
	}
	if resolver != nil {
		return resolver.ResolveGateway(ctx, client, stack.Namespace, stack.Name, mode)
	}
	return GatewayService(stack.Namespace, stack.Name, mode), nil
}

// GetGateway lists the selected LokiStack and discovers its gateway reference,
// preserving the list-only RBAC requirement for discovered queries.
func GetGateway(ctx context.Context, client dynamic.Interface, resolver GatewayResolver, namespace, name string) (backend.Reference, error) {
	list, err := client.Resource(lokiStackGVR).Namespace(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: fields.OneTermEqualSelector("metadata.name", name).String(),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list LokiStacks: %w", err)
	}

	for _, item := range list.Items {
		if item.GetNamespace() != namespace || item.GetName() != name {
			continue
		}

		var stack LokiStack
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(item.Object, &stack); err != nil {
			return nil, fmt.Errorf("failed to parse LokiStack: %w", err)
		}

		return resolveGateway(ctx, client, resolver, &stack)
	}

	return nil, fmt.Errorf("LokiStack %s/%s not found", namespace, name)
}

// GatewayService derives the gateway Service for a LokiStack tenants mode.
func GatewayService(namespace, stackName, tenantsMode string) *backend.ServiceRef {
	service := &backend.ServiceRef{Name: stackName + "-gateway-http", Namespace: namespace, Port: 8080, Scheme: "http"}
	if strings.HasPrefix(tenantsMode, OpenShiftTenantModePrefix) {
		service.Scheme = "https"
		service.BasePath = "/api/logs/v1"
	}
	return service
}

func getStatusFromConditions(conditions []metav1.Condition) string {
	for _, cond := range conditions {
		if cond.Status == metav1.ConditionTrue {
			return cond.Type
		}
	}
	return ""
}

func (l *LokiInstance) Reference() backend.Reference {
	return l.backend
}
