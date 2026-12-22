package kiali

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

type mockKialiInspector struct {
	available bool
}

func (m *mockKialiInspector) Discovery() api.AggregateDiscovery       { return m }
func (m *mockKialiInspector) Unstructured() api.AggregateUnstructured { return nil }
func (m *mockKialiInspector) BearerToken(ctx context.Context) api.Results[string] {
	return api.NewResults(ctx, m, func(context.Context, string) (string, error) { return "", nil })
}

func (m *mockKialiInspector) ResolveBackend(ctx context.Context, policy backend.Policy, ref backend.Reference) api.Results[backend.Target] {
	return api.NewResults(ctx, m, func(ctx context.Context, _ string) (backend.Target, error) {
		return policy.Resolve(ctx, ref)
	})
}

func (m *mockKialiInspector) GetTargets(context.Context) ([]string, error) {
	return []string{""}, nil
}
func (m *mockKialiInspector) GetDefaultTarget() string       { return "" }
func (m *mockKialiInspector) GetTargetParameterName() string { return "" }
func (m *mockKialiInspector) IsMultiTarget() bool            { return false }
func (m *mockKialiInspector) ServerResourcesForGroup(ctx context.Context, _ string) api.Results[[]*metav1.APIResourceList] {
	return api.NewResults(ctx, m, func(context.Context, string) ([]*metav1.APIResourceList, error) {
		list := &metav1.APIResourceList{}
		if m.available {
			list.APIResources = []metav1.APIResource{{Kind: KialiGVK.Kind}}
		}
		return []*metav1.APIResourceList{list}, nil
	})
}
func (m *mockKialiInspector) ServerResourcesForGroupVersion(ctx context.Context, groupVersion string) api.Results[*metav1.APIResourceList] {
	return api.NewResults(ctx, m, func(context.Context, string) (*metav1.APIResourceList, error) {
		list := &metav1.APIResourceList{}
		if m.available {
			list.APIResources = []metav1.APIResource{{Kind: KialiGVK.Kind}}
		}
		return list, nil
	})
}

type mockKialiInspectorWithCRs struct {
	mockKialiInspector
	crs []unstructured.Unstructured
}

func (m *mockKialiInspectorWithCRs) Unstructured() api.AggregateUnstructured {
	return &mockKialiUnstructured{crs: m.crs, tp: m}
}

type mockKialiUnstructured struct {
	crs []unstructured.Unstructured
	tp  api.TargetProvider
}

func (m *mockKialiUnstructured) Resource(gvr schema.GroupVersionResource) api.AggregateNamespaceableResourceInterface {
	if gvr != KialiGVR {
		return &mockKialiEmptyResource{tp: m.tp}
	}
	return &mockKialiNamespacedResource{crs: m.crs, tp: m.tp}
}

type mockKialiNamespacedResource struct {
	crs []unstructured.Unstructured
	tp  api.TargetProvider
}

func (m *mockKialiNamespacedResource) Namespace(string) api.AggregateResourceInterface { return m }
func (m *mockKialiNamespacedResource) List(ctx context.Context, _ metav1.ListOptions) api.Results[*unstructured.UnstructuredList] {
	return api.NewResults(ctx, m.tp, func(context.Context, string) (*unstructured.UnstructuredList, error) {
		return &unstructured.UnstructuredList{Items: m.crs}, nil
	})
}
func (m *mockKialiNamespacedResource) Get(ctx context.Context, _ string, _ metav1.GetOptions, _ ...string) api.Results[*unstructured.Unstructured] {
	return api.NewResults(ctx, m.tp, func(context.Context, string) (*unstructured.Unstructured, error) {
		return nil, nil
	})
}

type mockKialiEmptyResource struct {
	tp api.TargetProvider
}

func (m *mockKialiEmptyResource) Namespace(string) api.AggregateResourceInterface { return m }
func (m *mockKialiEmptyResource) List(ctx context.Context, _ metav1.ListOptions) api.Results[*unstructured.UnstructuredList] {
	return api.NewResults(ctx, m.tp, func(context.Context, string) (*unstructured.UnstructuredList, error) {
		return &unstructured.UnstructuredList{}, nil
	})
}
func (m *mockKialiEmptyResource) Get(ctx context.Context, _ string, _ metav1.GetOptions, _ ...string) api.Results[*unstructured.Unstructured] {
	return api.NewResults(ctx, m.tp, func(context.Context, string) (*unstructured.Unstructured, error) {
		return nil, nil
	})
}

func TestInternalServices(t *testing.T) {
	t.Run("uses status deployment fields and tries web_root defaults", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
			Status: KialiStatus{
				Deployment: KialiDeploymentStatus{
					InstanceName: "kiali",
					Namespace:    "istio-system",
				},
			},
		}
		services := internalServices(t.Context(), cr, false)
		if len(services) != 4 {
			t.Fatalf("expected 4 candidates (https+http × web_root variants), got %v", services)
		}
		want := []backend.ServiceRef{
			{Name: "kiali", Namespace: "istio-system", Port: 20001, Scheme: "https"},
			{Name: "kiali", Namespace: "istio-system", Port: 20001, Scheme: "https", BasePath: "/kiali"},
			{Name: "kiali", Namespace: "istio-system", Port: 20001, Scheme: "http"},
			{Name: "kiali", Namespace: "istio-system", Port: 20001, Scheme: "http", BasePath: "/kiali"},
		}
		for i, w := range want {
			if services[i] != w {
				t.Errorf("services[%d] = %+v, want %+v", i, services[i], w)
			}
		}
	})

	t.Run("honors explicit web_root and port", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Name: "my-kiali", Namespace: "mesh"},
			Spec: KialiSpec{
				Deployment: KialiDeploymentSpec{
					InstanceName: "my-kiali",
					Namespace:    "mesh",
				},
				Server: KialiServerSpec{
					Port:    20001,
					WebRoot: "/kiali",
				},
			},
		}
		services := internalServices(t.Context(), cr, false)
		if len(services) != 2 {
			t.Fatalf("expected 2 candidates (https+http), got %v", services)
		}
		for _, service := range services {
			if service.Name != "my-kiali" || service.Namespace != "mesh" || service.Port != 20001 || service.BasePath != "/kiali" {
				t.Fatalf("unexpected Service candidate: %+v", service)
			}
		}
	})

	t.Run("uses https when require_tls is enabled", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
			Status: KialiStatus{
				Deployment: KialiDeploymentStatus{
					InstanceName: "kiali",
					Namespace:    "istio-system",
				},
			},
		}
		services := internalServices(t.Context(), cr, true)
		if len(services) != 2 {
			t.Fatalf("expected 2 candidates, got %v", services)
		}
		if services[0].Scheme != "https" {
			t.Errorf("unexpected first Service: %+v", services[0])
		}
	})

	t.Run("web_schema does not affect candidate schemes (tries https and http)", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
			Spec: KialiSpec{
				Server: KialiServerSpec{WebSchema: "https"},
				Deployment: KialiDeploymentSpec{
					InstanceName: "kiali",
					Namespace:    "istio-system",
				},
			},
		}
		services := internalServices(t.Context(), cr, false)
		if len(services) != 4 {
			t.Fatalf("expected 4 candidates, got %v", services)
		}
		if services[0].Scheme != "https" || services[2].Scheme != "http" {
			t.Fatalf("expected https then http candidates, got %v", services)
		}
	})

	t.Run("require_tls probes https only even when web_schema is http", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
			Spec: KialiSpec{
				Server: KialiServerSpec{WebSchema: "http"},
				Deployment: KialiDeploymentSpec{
					InstanceName: "kiali",
					Namespace:    "istio-system",
				},
			},
		}
		services := internalServices(t.Context(), cr, true)
		if len(services) != 2 {
			t.Fatalf("expected 2 https candidates, got %v", services)
		}
		for _, service := range services {
			if service.Scheme != "https" {
				t.Fatalf("expected only https candidates, got %v", services)
			}
		}
	})
}

func TestProbeStatusURL(t *testing.T) {
	t.Run("returns true for valid status payload", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/status" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"Kiali state": "running"},
			})
		}))
		defer srv.Close()

		if !probeStatusURL(context.Background(), srv.URL, &Config{Url: srv.URL, Insecure: true}, nil, "") {
			t.Fatal("expected probe to succeed")
		}
	})

	t.Run("returns false for missing status object", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"externalServices":[]}`))
		}))
		defer srv.Close()
		if probeStatusURL(context.Background(), srv.URL, &Config{Url: srv.URL, Insecure: true}, nil, "") {
			t.Fatal("expected probe to fail")
		}
	})

	t.Run("returns false on connection error", func(t *testing.T) {
		if probeStatusURL(context.Background(), "http://127.0.0.1:1", &Config{Url: "http://127.0.0.1:1", Insecure: true}, nil, "") {
			t.Fatal("expected probe to fail for unreachable URL")
		}
	})
}

func TestHasKiali_ConfiguredURL(t *testing.T) {
	t.Run("enables when configured URL passes status probe", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"Kiali state": "running"},
			})
		}))
		defer srv.Close()

		if !HasKiali(context.Background(), kialiTestConfig(srv.URL), nil) {
			t.Fatal("expected HasKiali true for reachable configured URL")
		}
	})

	t.Run("disables when configured URL fails status probe", func(t *testing.T) {
		if HasKiali(context.Background(), kialiTestConfig("http://127.0.0.1:1"), nil) {
			t.Fatal("expected HasKiali false for unreachable configured URL")
		}
	})
}

func TestHasKiali_DiscoverFromCR(t *testing.T) {
	t.Run("returns false when no URL and provider cannot access cluster", func(t *testing.T) {
		if HasKiali(context.Background(), config.New(), &mockKialiInspector{available: true}) {
			t.Fatal("expected false without cluster access for discovery")
		}
	})

	t.Run("discoverAndValidate finds CR but fails when service unreachable", func(t *testing.T) {
		cr := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "kiali.io/v1alpha1",
			"kind":       "Kiali",
			"metadata":   map[string]any{"name": "kiali", "namespace": "istio-system"},
		}}
		inspector := &mockKialiInspectorWithCRs{crs: []unstructured.Unstructured{*cr}}
		service, _, ok := discoverAndValidateInternalService(context.Background(), inspector, &Config{}, nil, "")
		if ok || service.Name != "" {
			t.Fatalf("expected discovery to fail for unreachable in-cluster Service, got %+v", service)
		}
	})
}

func TestHasKiali_NoURLNoCR(t *testing.T) {
	if HasKiali(context.Background(), config.New(), nil) {
		t.Fatal("expected false when no URL and no cluster access")
	}
}

func TestProbeCandidateServices(t *testing.T) {
	t.Run("checks destination namespace against configured scope", func(t *testing.T) {
		cfg := &Config{AllowedNamespaces: []string{"istio-system"}, Insecure: true}
		candidates := []backend.ServiceRef{{Name: "kiali", Namespace: "tenant-a", Port: 20001}}
		_, ok := probeCandidateServices(t.Context(), candidates, cfg, config.BaseDefault(), "secret", &mockKialiInspector{})
		if ok {
			t.Fatal("expected an out-of-scope Service to be rejected")
		}
	})
}
