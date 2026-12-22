package kiali

import (
	"context"
	"fmt"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/sets"
)

// KialiGVR is the GroupVersionResource for Kiali CRs.
var KialiGVR = schema.GroupVersionResource{
	Group:    KialiGVK.Group,
	Version:  KialiGVK.Version,
	Resource: "kialis",
}

const defaultKialiPort int64 = 20001

// serviceURLSchemes returns scheme(s) for in-cluster Service URL candidates.
// With requireTLS, only https is used (plain http is not allowed). Otherwise both
// https and http are listed; probeCandidateServices tries https first and only falls
// back to http if no https candidate answers GET /api/status.
func serviceURLSchemes(requireTLS bool) []string {
	if requireTLS {
		return []string{"https"}
	}
	return []string{"https", "http"}
}

// internalServices builds candidate in-cluster Service references for a Kiali CR.
// Prefer values from status/spec; fall back to CR metadata and Kiali defaults.
func internalServices(ctx context.Context, cr *KialiCR, requireTLS bool) []backend.ServiceRef {
	if cr == nil {
		return nil
	}
	instanceName := cr.Status.Deployment.InstanceName
	if instanceName == "" {
		instanceName = cr.Spec.Deployment.InstanceName
	}
	if instanceName == "" {
		instanceName = cr.GetName()
	}
	if instanceName == "" {
		instanceName = "kiali"
	}

	ns := deploymentNamespaceFromCR(cr)
	port := cr.Spec.Server.Port
	if port <= 0 {
		port = defaultKialiPort
	}
	if port > 65535 {
		klogutil.LogWarn(klogutil.FromContext(ctx),
			"Skipping Kiali CR Service discovery: invalid server port",
			klogutil.Field("namespace", cr.Namespace),
			klogutil.Field("name", cr.Name),
			klogutil.Field("port", port))
		return nil
	}

	schemes := serviceURLSchemes(requireTLS)

	roots := []string{cr.Spec.Server.WebRoot}
	if roots[0] == "" || roots[0] == "/" {
		roots = []string{"", "/kiali"}
	}

	out := make([]backend.ServiceRef, 0, len(schemes)*len(roots))
	for _, scheme := range schemes {
		for _, root := range roots {
			out = append(out, backend.ServiceRef{
				Name: instanceName, Namespace: ns, Port: int(port),
				BasePath: root, Scheme: scheme,
			})
		}
	}
	return out
}

func kialiFromUnstructured(obj *unstructured.Unstructured) (*KialiCR, error) {
	if obj == nil {
		return nil, fmt.Errorf("kiali CR is nil")
	}
	var cr KialiCR
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &cr); err != nil {
		return nil, err
	}
	return &cr, nil
}

func kialiCRsFromUnstructuredList(ctx context.Context, items []unstructured.Unstructured) []*KialiCR {
	out := make([]*KialiCR, 0, len(items))
	for i := range items {
		cr, err := kialiFromUnstructured(&items[i])
		if err != nil {
			klogutil.FromContext(ctx).V(2).Info("failed to decode Kiali CR", "error", err)
			continue
		}
		out = append(out, cr)
	}
	return out
}

// listKialiCRs returns Kiali CRs in the given namespaces. Returns nil when none exist or on error.
func listKialiCRs(ctx context.Context, inspector api.ClusterInspector, namespaces []string) []*KialiCR {
	if inspector == nil || len(namespaces) == 0 {
		return nil
	}
	unstructuredAPI := inspector.Unstructured()
	if unstructuredAPI == nil {
		return nil
	}
	if DiscoverAllNamespaces(namespaces) {
		return listKialiCRsClusterWide(ctx, unstructuredAPI)
	}
	out := make([]*KialiCR, 0)
	for _, ns := range namespaces {
		list, err := unstructuredAPI.Resource(KialiGVR).Namespace(ns).List(ctx, metav1.ListOptions{}).Default()
		if err != nil {
			klogutil.FromContext(ctx).V(2).Info("failed to list Kiali CRs", "namespace", ns, "error", err)
			continue
		}
		if list == nil || len(list.Items) == 0 {
			continue
		}
		out = append(out, kialiCRsFromUnstructuredList(ctx, list.Items)...)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func listKialiCRsClusterWide(ctx context.Context, unstructuredAPI api.AggregateUnstructured) []*KialiCR {
	list, err := unstructuredAPI.Resource(KialiGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{}).Default()
	if err != nil {
		klogutil.FromContext(ctx).V(2).Info("failed to list Kiali CRs cluster-wide", "error", err)
		return nil
	}
	if list == nil || len(list.Items) == 0 {
		return nil
	}
	out := kialiCRsFromUnstructuredList(ctx, list.Items)
	if len(out) == 0 {
		return nil
	}
	return out
}

// discoverAndValidateInternalService finds a Kiali CR and returns the first
// authorized Service candidate that responds successfully to GET /api/status.
// Listed CRs are returned when present so DNS fallback can reuse them without a second list.
func discoverAndValidateInternalService(ctx context.Context, inspector api.ClusterInspector, kialiCfg *Config, serverCfg *config.Config, bearerToken string) (backend.ServiceRef, []*KialiCR, bool) {
	namespaces := urlDiscoveryNamespaces(kialiCfg)
	crs := listKialiCRs(ctx, inspector, namespaces)
	if len(crs) == 0 {
		return backend.ServiceRef{}, nil, false
	}

	requireTLS := serverCfg != nil && serverCfg.RequireTLS.Get()
	candidates := make([]backend.ServiceRef, 0, len(crs)*2)
	for _, cr := range crs {
		candidates = append(candidates, internalServices(ctx, cr, requireTLS)...)
	}
	service, ok := probeCandidateServices(ctx, candidates, kialiCfg, serverCfg, bearerToken, inspector)
	if ok {
		klogutil.FromContext(ctx).V(1).Info("discovered reachable Kiali Service from CR", "namespace", service.Namespace, "service", service.Name)
		return service, crs, true
	}
	klogutil.FromContext(ctx).V(1).Info("Kiali CR(s) found but no reachable in-cluster URL")
	return backend.ServiceRef{}, crs, false
}

// namespacesForServiceDNSProbe returns the namespace list used for kiali.<ns>.svc
// fallbacks after CR-based discovery. It matches allowed_namespaces (or the default).
// With "**", namespaces come from deployment namespaces on crs (same CR list as discovery),
// not from a cluster Namespace list.
func namespacesForServiceDNSProbe(configured []string, crs []*KialiCR) []string {
	if !DiscoverAllNamespaces(configured) {
		return configured
	}
	if len(crs) == 0 {
		return nil
	}
	return deploymentNamespacesFromCRs(crs)
}

func deploymentNamespacesFromCRs(crs []*KialiCR) []string {
	seen := sets.New[string]()
	out := make([]string, 0, len(crs))
	for _, cr := range crs {
		ns := deploymentNamespaceFromCR(cr)
		if ns == "" || seen.Has(ns) {
			continue
		}
		seen.Insert(ns)
		out = append(out, ns)
	}
	return out
}

func deploymentNamespaceFromCR(cr *KialiCR) string {
	if cr == nil {
		return ""
	}
	ns := cr.Status.Deployment.Namespace
	if ns == "" {
		ns = cr.Spec.Deployment.Namespace
	}
	if ns == "" {
		ns = cr.GetNamespace()
	}

	return ns
}
