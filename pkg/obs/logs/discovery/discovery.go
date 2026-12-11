package discovery

import (
	"context"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	baseURL   string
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

		tenantsMode := ""
		if stack.Spec.Tenants != nil {
			tenantsMode = stack.Spec.Tenants.Mode
		}
		baseURL, err := resolveBaseURL(ctx, k8sClient, resolver, stack.Namespace, stack.Name, tenantsMode)
		if err != nil {
			return nil, err
		}
		instances = append(instances, LokiInstance{
			Namespace: stack.Namespace,
			Name:      stack.Name,
			Status:    getStatusFromConditions(stack.Status.Conditions),
			baseURL:   baseURL,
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

func resolveBaseURL(ctx context.Context, k8sClient dynamic.Interface, resolver GatewayResolver, namespace, stackName, tenantsMode string) (string, error) {
	if resolver != nil {
		return resolver.ResolveGatewayURL(ctx, k8sClient, namespace, stackName, tenantsMode)
	}
	return ServiceDNSGatewayURL(namespace, stackName, tenantsMode), nil
}

// ServiceDNSGatewayURL is the in-cluster LokiStack gateway URL.
// OpenShift tenant modes use HTTPS and /api/logs/v1 (service CA).
func ServiceDNSGatewayURL(namespace, stackName, tenantsMode string) string {
	gatewaySvcName := fmt.Sprintf("%s-gateway-http", stackName)
	if strings.HasPrefix(tenantsMode, OpenShiftTenantModePrefix) {
		return fmt.Sprintf("https://%s.%s.svc:8080/api/logs/v1", gatewaySvcName, namespace)
	}
	return fmt.Sprintf("http://%s.%s.svc:8080", gatewaySvcName, namespace)
}

func getStatusFromConditions(conditions []metav1.Condition) string {
	for _, cond := range conditions {
		if cond.Status == metav1.ConditionTrue {
			return cond.Type
		}
	}
	return ""
}

func (l *LokiInstance) GetURL() string {
	return l.baseURL
}
