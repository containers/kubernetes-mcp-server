package kiali

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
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

func TestInternalServiceURLs(t *testing.T) {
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
		urls := internalServiceURLs(cr, false)
		if len(urls) != 4 {
			t.Fatalf("expected 4 candidates (https+http × web_root variants), got %v", urls)
		}
		want := []string{
			"https://kiali.istio-system.svc:20001",
			"https://kiali.istio-system.svc:20001/kiali",
			"http://kiali.istio-system.svc:20001",
			"http://kiali.istio-system.svc:20001/kiali",
		}
		for i, w := range want {
			if urls[i] != w {
				t.Errorf("urls[%d] = %q, want %q", i, urls[i], w)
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
		urls := internalServiceURLs(cr, false)
		if len(urls) != 2 {
			t.Fatalf("expected 2 candidates (https+http), got %v", urls)
		}
		if urls[0] != "https://my-kiali.mesh.svc:20001/kiali" || urls[1] != "http://my-kiali.mesh.svc:20001/kiali" {
			t.Fatalf("unexpected URLs: %v", urls)
		}
	})

	t.Run("rejects non-DNS1123 instance_name", func(t *testing.T) {
		for _, instanceName := range []string{
			"example.test:8080#",
			"x@example.test#",
			"example.test@",
		} {
			cr := &KialiCR{
				ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
				Spec: KialiSpec{
					Deployment: KialiDeploymentSpec{
						InstanceName: instanceName,
						Namespace:    "istio-system",
					},
					Server: KialiServerSpec{WebRoot: "/kiali"},
				},
			}
			if urls := internalServiceURLs(cr, false); len(urls) != 0 {
				t.Fatalf("expected no URLs for instance_name %q, got %v", instanceName, urls)
			}
		}
	})

	t.Run("rejects absolute or scheme-relative web_root", func(t *testing.T) {
		for _, webRoot := range []string{
			"@example.test/",
			"@example.test/kiali",
			"//example.test/",
			"example.test/kiali",
		} {
			cr := &KialiCR{
				ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
				Spec: KialiSpec{
					Deployment: KialiDeploymentSpec{
						InstanceName: "kiali",
						Namespace:    "istio-system",
					},
					Server: KialiServerSpec{WebRoot: webRoot},
				},
			}
			if urls := internalServiceURLs(cr, false); len(urls) != 0 {
				t.Fatalf("expected no URLs for web_root %q, got %v", webRoot, urls)
			}
		}
	})

	t.Run("rejects invalid namespace", func(t *testing.T) {
		cr := &KialiCR{
			ObjectMeta: metav1.ObjectMeta{Name: "kiali", Namespace: "istio-system"},
			Spec: KialiSpec{
				Deployment: KialiDeploymentSpec{
					InstanceName: "kiali",
					Namespace:    "not@valid",
				},
			},
		}
		if urls := internalServiceURLs(cr, false); len(urls) != 0 {
			t.Fatalf("expected no URLs for invalid namespace, got %v", urls)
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
		urls := internalServiceURLs(cr, true)
		if len(urls) != 2 {
			t.Fatalf("expected 2 candidates, got %v", urls)
		}
		if urls[0] != "https://kiali.istio-system.svc:20001" {
			t.Errorf("unexpected first URL: %s", urls[0])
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
		urls := internalServiceURLs(cr, false)
		if len(urls) != 4 {
			t.Fatalf("expected 4 candidates, got %v", urls)
		}
		if !strings.HasPrefix(urls[0], "https://") || !strings.HasPrefix(urls[2], "http://") {
			t.Fatalf("expected https then http candidates, got %v", urls)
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
		urls := internalServiceURLs(cr, true)
		if len(urls) != 2 {
			t.Fatalf("expected 2 https candidates, got %v", urls)
		}
		for _, u := range urls {
			if !strings.HasPrefix(u, "https://") {
				t.Fatalf("expected only https URLs, got %v", urls)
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

		if !probeStatusURL(context.Background(), srv.URL, &Config{Url: srv.URL}, nil, "", false) {
			t.Fatal("expected probe to succeed")
		}
	})

	t.Run("returns false for missing status object", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"externalServices":[]}`))
		}))
		defer srv.Close()
		if probeStatusURL(context.Background(), srv.URL, nil, nil, "", false) {
			t.Fatal("expected probe to fail")
		}
	})

	t.Run("returns false on connection error", func(t *testing.T) {
		if probeStatusURL(context.Background(), "http://127.0.0.1:1", nil, nil, "", false) {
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
		url, _, ok := discoverAndValidateInternalURL(context.Background(), inspector, &Config{}, nil, "")
		if ok || url != "" {
			t.Fatalf("expected discovery to fail for unreachable in-cluster URL, got %q", url)
		}
	})
}

func TestHasKiali_NoURLNoCR(t *testing.T) {
	if HasKiali(context.Background(), config.New(), nil) {
		t.Fatal("expected false when no URL and no cluster access")
	}
}

func TestHasKiali_IsolatesDiscoveredURLAcrossConfigs(t *testing.T) {
	ctx := context.Background()

	cfgA := config.New()
	setDiscoveredURL(cfgA, credentialKey("token-a"),
		"https://kiali-cluster-a.istio-system.svc:20001/kiali")
	t.Cleanup(func() { clearDiscoveredURLs(cfgA) })

	t.Run("distinct config does not inherit cfgA discovered endpoint", func(t *testing.T) {
		cfgB := config.New()
		kB, err := NewKiali(cfgB, &rest.Config{Host: "https://cluster-b.example:6443", BearerToken: "token-b"})
		if err != nil {
			t.Fatal(err)
		}
		if kB.kialiURL != "" {
			t.Fatalf("cfgB must not inherit cfgA discovered Kiali URL, got %q", kB.kialiURL)
		}
	})

	t.Run("probing second config does not clobber cfgA discovered endpoint", func(t *testing.T) {
		cfgB := config.New()
		if HasKiali(ctx, cfgB, nil) {
			t.Fatal("expected HasKiali false without URL or cluster access")
		}

		kA, err := NewKiali(cfgA, &rest.Config{Host: "https://cluster-a.example:6443", BearerToken: "token-a"})
		if err != nil {
			t.Fatal(err)
		}
		want := "https://kiali-cluster-a.istio-system.svc:20001/kiali"
		if kA.kialiURL != want {
			t.Fatalf("expected %q, got %q", want, kA.kialiURL)
		}
	})
}

func TestDiscoveredURL_IsolatedPerCredential(t *testing.T) {
	cfg := config.New()
	setDiscoveredURL(cfg, credentialKey("token-a"),
		"https://kiali-cluster-a.istio-system.svc:20001/kiali")
	t.Cleanup(func() { clearDiscoveredURLs(cfg) })

	t.Run("client with the discovering credentials reuses the URL", func(t *testing.T) {
		k, err := NewKiali(cfg, &rest.Config{Host: "https://cluster-a.example:6443", BearerToken: "token-a"})
		if err != nil {
			t.Fatal(err)
		}
		want := "https://kiali-cluster-a.istio-system.svc:20001/kiali"
		if k.kialiURL != want {
			t.Fatalf("expected %q, got %q", want, k.kialiURL)
		}
	})

	t.Run("client with other credentials does not reuse the URL", func(t *testing.T) {
		k, err := NewKiali(cfg, &rest.Config{Host: "https://cluster-b.example:6443", BearerToken: "token-b"})
		if err != nil {
			t.Fatal(err)
		}
		if k.kialiURL != "" {
			t.Fatalf("cluster-B client must not pick up URL discovered with cluster A's credentials, got %q", k.kialiURL)
		}
	})

	t.Run("empty credential key matches only empty-key lookups", func(t *testing.T) {
		setDiscoveredURL(cfg, credentialKey(""), "https://kiali.incluster.svc:20001")
		k, err := NewKiali(cfg, &rest.Config{Host: "https://cluster.example:6443"})
		if err != nil {
			t.Fatal(err)
		}
		want := "https://kiali.incluster.svc:20001"
		if k.kialiURL != want {
			t.Fatalf("expected %q, got %q", want, k.kialiURL)
		}
	})
}

func TestStoreDiscoveredURL_ScopedToServerConfig(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	t.Cleanup(func() { clearDiscoveredURLs(cfg) })

	if HasKiali(ctx, cfg, nil) {
		t.Fatal("expected HasKiali false without URL or cluster access")
	}

	storeDiscoveredURL(ctx, cfg, credentialKey("token-a"), "https://kiali.istio-system.svc:20001/kiali")

	client, err := NewKiali(cfg, &rest.Config{Host: "https://cluster-a.example:6443", BearerToken: "token-a"})
	if err != nil {
		t.Fatal(err)
	}
	want := "https://kiali.istio-system.svc:20001/kiali"
	if client.kialiURL != want {
		t.Fatalf("expected %q, got %q", want, client.kialiURL)
	}
}

func TestProbeCandidateURLs(t *testing.T) {
	t.Run("returns first reachable URL", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"Kiali state": "running"},
			})
		}))
		defer srv.Close()

		url, ok := probeCandidateURLs(context.Background(), []string{
			"http://127.0.0.1:1",
			srv.URL,
			"http://127.0.0.1:2",
		}, nil, nil, "")
		if !ok || url != srv.URL {
			t.Fatalf("expected reachable URL %q, got %q ok=%v", srv.URL, url, ok)
		}
	})

	t.Run("probes https before http and skips http when https works", func(t *testing.T) {
		var httpHits atomic.Int32
		handler := func(hits *atomic.Int32) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status": map[string]any{"Kiali state": "running"},
				})
			}
		}
		httpSrv := httptest.NewServer(handler(&httpHits))
		defer httpSrv.Close()
		httpsSrv := httptest.NewTLSServer(handler(new(atomic.Int32)))
		defer httpsSrv.Close()

		cfg := &Config{Insecure: true}
		url, ok := probeCandidateURLs(context.Background(), []string{
			httpSrv.URL, // listed first on purpose
			httpsSrv.URL,
		}, cfg, nil, "")
		if !ok {
			t.Fatal("expected a reachable URL")
		}
		if !strings.HasPrefix(url, "https://") {
			t.Fatalf("expected https to win, got %q", url)
		}
		if httpHits.Load() != 0 {
			t.Fatalf("expected http not to be probed when https succeeds, got %d hits", httpHits.Load())
		}
	})
}
