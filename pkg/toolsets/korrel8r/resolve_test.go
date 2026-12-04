package korrel8r_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/openshift"
	adapter "github.com/containers/kubernetes-mcp-server/pkg/toolsets/korrel8r"
	upstream "github.com/korrel8r/korrel8r/pkg/mcp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
)

// discoveryKube serves a fake dynamic client and trusts the given TLS servers.
type discoveryKube struct {
	api.KubernetesClient
	dynamic *dynamicfake.FakeDynamicClient
	ca      []byte
	host    string // Cluster API server; defaults to https://cluster.example.
}

func (k *discoveryKube) DynamicClient() dynamic.Interface { return k.dynamic }
func (k *discoveryKube) RESTConfig() *rest.Config {
	host := k.host
	if host == "" {
		host = "https://cluster.example"
	}
	return &rest.Config{Host: host, TLSClientConfig: rest.TLSClientConfig{CAData: k.ca}}
}

func newDiscoveryKube(servers []*httptest.Server, objects ...runtime.Object) *discoveryKube {
	k := &discoveryKube{dynamic: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			discovery.ServicesGVR: "ServiceList",
			openshift.RouteGVR:    "RouteList",
		}, objects...)}
	for _, s := range servers {
		k.ca = append(k.ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})...)
	}
	return k
}

// korrel8rService is a discoverable Service with the given number of ports.
func korrel8rService(namespace, name string, ports int) *unstructured.Unstructured {
	portList := []any{}
	for i := range ports {
		portList = append(portList, map[string]any{"name": fmt.Sprintf("p%d", i), "port": int64(8443 + i)})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"namespace": namespace, "name": name,
			"labels": map[string]any{discovery.NameLabel: discovery.NameValue}},
		"spec": map[string]any{"ports": portList},
	}}
}

// routeTo is a Route named after the Service whose host is the test server.
func routeTo(namespace, name string, server *httptest.Server) *unstructured.Unstructured {
	u, _ := url.Parse(server.URL)
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "route.openshift.io/v1", "kind": "Route",
		"metadata": map[string]any{"namespace": namespace, "name": name},
		"spec":     map[string]any{"host": u.Host, "to": map[string]any{"name": name}},
	}}
}

// domainServer answers /domains with a single domain named after the server.
func domainServer(name string) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"` + name + `"}]`))
	}))
}

// discoveryParams calls with use_route discovery (or a configured url, if non-empty) against kube.
func (s *Suite) discoveryParams(ctx context.Context, kube *discoveryKube, configuredURL string, args map[string]any) api.ToolHandlerParams {
	toml := "[toolset_configs.\"observability/korrel8r\"]\nuse_route = true\n"
	if configuredURL != "" {
		toml += fmt.Sprintf("url = %q\n", configuredURL)
	}
	cfg, err := config.ReadToml(s.T().Context(), []byte(toml), config.WithBaseDefault())
	s.Require().NoError(err)
	ctx = context.WithValue(ctx, kubernetes.OAuthAuthorizationHeader, "Bearer token")
	return api.ToolHandlerParams{Context: ctx, Config: cfg, KubernetesClient: kube, Request: request(args)}
}

// listDomains calls korrel8r_list_domains on ts and returns the text or the error.
func (s *Suite) listDomains(ts *adapter.Toolset, params api.ToolHandlerParams) (string, error) {
	result, err := s.toolOf(ts, upstream.ListDomains).Handler(params)
	s.Require().NoError(err)
	if result.Error != nil {
		return "", result.Error
	}
	return result.ContentBlocks[0].Text(), nil
}

func (s *Suite) toolOf(ts *adapter.Toolset, name string) api.ServerTool {
	for _, t := range ts.GetTools(s.T().Context(), api.ToolsetContext{}) {
		if t.Tool.Name == "korrel8r_"+name || t.Tool.Name == name {
			return t
		}
	}
	s.T().Fatalf("tool %s not found", name)
	return api.ServerTool{}
}

// noInstancesError is reported when discovery finds no usable Service.
const noInstancesError = `korrel8r: no usable korrel8r Service found (label app.kubernetes.io/name=korrel8r, with exactly one port or, with use_route, an OpenShift Route); set [toolset_configs."observability/korrel8r"].url`

func (s *Suite) TestResolution() {
	a, b := domainServer("A"), domainServer("B")
	defer a.Close()
	defer b.Close()
	servers := []*httptest.Server{a, b}
	ctx := s.T().Context()

	s.Run("configured url wins over discovery", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "a", 1), routeTo("ns", "a", a))
		text, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, kube, b.URL, nil))
		s.Require().NoError(err)
		s.Contains(text, `"B"`)
	})
	s.Run("single instance used automatically", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "a", 1), routeTo("ns", "a", a))
		text, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Contains(text, `"A"`)
	})
	s.Run("no instances", func() {
		_, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, newDiscoveryKube(servers), "", nil))
		s.EqualError(err, noInstancesError)
	})
	s.Run("several instances", func() {
		kube := newDiscoveryKube(servers,
			korrel8rService("ns1", "a", 1), routeTo("ns1", "a", a),
			korrel8rService("ns2", "b", 1), routeTo("ns2", "b", b))
		_, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", nil))
		s.Require().Error(err)
		s.Contains(err.Error(), "korrel8r: 2 korrel8r instances found and none is selected for this session. Call korrel8r_instances with namespace and name to select one:\n")
		s.Contains(err.Error(), "  ns1/a  "+a.URL)
		s.Contains(err.Error(), "  ns2/b  "+b.URL)
	})
	s.Run("Service without a usable port is ignored", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "two", 2))
		_, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", nil))
		s.EqualError(err, noInstancesError)
	})
	s.Run("discovery runs on every call", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns1", "a", 1), routeTo("ns1", "a", a))
		ts := &adapter.Toolset{}
		_, err := s.listDomains(ts, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		_, err = kube.dynamic.Resource(discovery.ServicesGVR).Namespace("ns2").Create(ctx, korrel8rService("ns2", "b", 1), metav1.CreateOptions{})
		s.Require().NoError(err)
		_, err = s.listDomains(ts, s.discoveryParams(ctx, kube, "", nil))
		s.ErrorContains(err, "2 korrel8r instances found", "a new instance is noticed immediately")
	})
}

// countingServer is a domain server that counts new connections.
func countingServer(name string, conns *atomic.Int32) *httptest.Server {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"` + name + `"}]`))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	server.StartTLS()
	return server
}

func (s *Suite) TestBackendsShared() {
	var aConns, bConns atomic.Int32
	a, b := countingServer("A", &aConns), countingServer("B", &bConns)
	defer a.Close()
	defer b.Close()
	// Two clusters, each discovering its own instance, under one server
	// configuration (part of the backend key, stable between reloads).
	kubeA := newDiscoveryKube([]*httptest.Server{a, b}, korrel8rService("ns", "a", 1), routeTo("ns", "a", a))
	kubeB := newDiscoveryKube([]*httptest.Server{a, b}, korrel8rService("ns", "a", 1), routeTo("ns", "a", b))
	kubeB.host = "https://other-cluster.example"
	paramsA := s.discoveryParams(s.T().Context(), kubeA, "", nil)
	paramsB := paramsA
	paramsB.KubernetesClient = kubeB
	ts := &adapter.Toolset{}
	for range 2 {
		for _, params := range []api.ToolHandlerParams{paramsA, paramsB} {
			_, err := s.listDomains(ts, params)
			s.Require().NoError(err)
		}
	}
	s.Equal(int32(1), aConns.Load(), "backend for A is reused")
	s.Equal(int32(1), bConns.Load(), "backend for B is reused")
}
