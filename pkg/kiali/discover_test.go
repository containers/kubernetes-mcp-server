package kiali

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
)

type namespaceFilteringUnstructured struct {
	tp api.TargetProvider
}

func (m *namespaceFilteringUnstructured) Resource(gvr schema.GroupVersionResource) api.AggregateNamespaceableResourceInterface {
	if gvr != KialiGVR {
		return &mockKialiEmptyResource{tp: m.tp}
	}
	return &namespaceFilteringNamespacedResource{tp: m.tp}
}

type namespaceFilteringNamespacedResource struct {
	namespace string
	tp        api.TargetProvider
}

func (m *namespaceFilteringNamespacedResource) Namespace(ns string) api.AggregateResourceInterface {
	return &namespaceFilteringNamespacedResource{namespace: ns, tp: m.tp}
}

func (m *namespaceFilteringNamespacedResource) List(ctx context.Context, _ metav1.ListOptions) api.Results[*unstructured.UnstructuredList] {
	return api.NewResults(ctx, m.tp, func(context.Context, string) (*unstructured.UnstructuredList, error) {
		if m.namespace != "istio-system" && m.namespace != metav1.NamespaceAll {
			return &unstructured.UnstructuredList{}, nil
		}
		cr := unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "kiali.io/v1alpha1",
			"kind":       "Kiali",
			"metadata":   map[string]any{"name": "kiali", "namespace": "istio-system"},
		}}
		return &unstructured.UnstructuredList{Items: []unstructured.Unstructured{cr}}, nil
	})
}

func (m *namespaceFilteringNamespacedResource) Get(ctx context.Context, _ string, _ metav1.GetOptions, _ ...string) api.Results[*unstructured.Unstructured] {
	return api.NewResults(ctx, m.tp, func(context.Context, string) (*unstructured.Unstructured, error) {
		return nil, nil
	})
}

type namespaceFilteringInspector struct {
	mockKialiInspector
}

func (m *namespaceFilteringInspector) Unstructured() api.AggregateUnstructured {
	return &namespaceFilteringUnstructured{tp: m}
}

func TestListKialiCRs_RespectsAllowedNamespaces(t *testing.T) {
	inspector := &namespaceFilteringInspector{mockKialiInspector: mockKialiInspector{available: true}}

	t.Run("finds CR in default istio-system", func(t *testing.T) {
		crs := listKialiCRs(context.Background(), inspector, []string{"istio-system"})
		if len(crs) != 1 {
			t.Fatalf("expected 1 CR in istio-system, got %d", len(crs))
		}
	})

	t.Run("skips namespaces outside allowed list", func(t *testing.T) {
		crs := listKialiCRs(context.Background(), inspector, []string{"other-ns"})
		if len(crs) != 0 {
			t.Fatalf("expected no CRs outside allowed namespaces, got %d", len(crs))
		}
	})

	t.Run("wildcard lists CRs cluster-wide", func(t *testing.T) {
		crs := listKialiCRs(context.Background(), inspector, []string{DiscoveryAllNamespacesWildcard})
		if len(crs) != 1 {
			t.Fatalf("expected 1 CR with cluster-wide list, got %d", len(crs))
		}
	})
}

func TestNamespacesForServiceDNSProbe(t *testing.T) {
	t.Run("uses configured namespaces", func(t *testing.T) {
		got := namespacesForServiceDNSProbe([]string{"mesh", "istio-system"}, nil)
		if len(got) != 2 || got[0] != "mesh" {
			t.Fatalf("expected configured list, got %v", got)
		}
	})

	t.Run("wildcard derives probe namespaces from cluster-wide Kiali CRs", func(t *testing.T) {
		inspector := &namespaceFilteringInspector{mockKialiInspector: mockKialiInspector{available: true}}
		crs := listKialiCRs(context.Background(), inspector, []string{DiscoveryAllNamespacesWildcard})
		got := namespacesForServiceDNSProbe([]string{DiscoveryAllNamespacesWildcard}, crs)
		if len(got) != 1 || got[0] != "istio-system" {
			t.Fatalf("expected [istio-system] from CR, got %v", got)
		}
	})

	t.Run("wildcard omits non-DNS1123 CR deployment namespaces", func(t *testing.T) {
		crs := []*KialiCR{{
			ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "tenant-a"},
			Spec: KialiSpec{
				Deployment: KialiDeploymentSpec{Namespace: "x@example.test/"},
			},
		}}
		got := namespacesForServiceDNSProbe([]string{DiscoveryAllNamespacesWildcard}, crs)
		if len(got) != 0 {
			t.Fatalf("expected no probe namespaces for invalid deployment namespace, got %v", got)
		}
	})
}

func TestDeploymentNamespaceFromCR(t *testing.T) {
	t.Run("returns valid namespace", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-a"},
			Spec:       KialiSpec{Deployment: KialiDeploymentSpec{Namespace: "istio-system"}},
		}
		if got := deploymentNamespaceFromCR(cr); got != "istio-system" {
			t.Fatalf("got %q, want istio-system", got)
		}
	})

	t.Run("rejects non-DNS1123 namespaces", func(t *testing.T) {
		for _, ns := range []string{
			"x@example.test/",
			"example.test:443#",
			"not_a_label:80#",
		} {
			cr := &KialiCR{
				ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-a"},
				Spec:       KialiSpec{Deployment: KialiDeploymentSpec{Namespace: ns}},
			}
			if got := deploymentNamespaceFromCR(cr); got != "" {
				t.Fatalf("expected empty for %q, got %q", ns, got)
			}
		}
	})
}

func TestWellKnownInternalURLs(t *testing.T) {
	urls := wellKnownInternalURLs([]string{"istio-system", "mesh"}, false)
	if len(urls) != 8 {
		t.Fatalf("expected 8 URLs, got %v", urls)
	}
	if urls[0] != "https://kiali.istio-system.svc:20001" {
		t.Errorf("unexpected first URL: %s", urls[0])
	}
	if urls[4] != "https://kiali.mesh.svc:20001" {
		t.Errorf("unexpected fifth URL: %s", urls[4])
	}

	t.Run("skips non-DNS1123 namespaces", func(t *testing.T) {
		invalidNS := "x@example.test/"
		urls := wellKnownInternalURLs([]string{"istio-system", invalidNS, "mesh"}, true)
		if len(urls) != 4 {
			t.Fatalf("expected 4 https URLs from valid namespaces only, got %v", urls)
		}
		for _, u := range urls {
			if strings.Contains(u, "@") || strings.Contains(u, invalidNS) {
				t.Fatalf("invalid namespace leaked into candidates: %v", urls)
			}
		}
	})
}
