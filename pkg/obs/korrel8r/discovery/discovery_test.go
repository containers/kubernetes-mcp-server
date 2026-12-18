package discovery_test

import (
	"context"
	"errors"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/stretchr/testify/suite"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

type DiscoverySuite struct{ suite.Suite }

func TestDiscovery(t *testing.T) { suite.Run(t, new(DiscoverySuite)) }

// service returns a Service labelled app.kubernetes.io/name=app with the given ports.
func service(namespace, name, app string, ports ...map[string]any) *unstructured.Unstructured {
	portList := make([]any, 0, len(ports))
	for _, p := range ports {
		portList = append(portList, p)
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata": map[string]any{
			"namespace": namespace,
			"name":      name,
			"labels":    map[string]any{"app.kubernetes.io/name": app},
		},
		"spec": map[string]any{"ports": portList},
	}}
}

func port(name string, number int64) map[string]any {
	return map[string]any{"name": name, "port": number}
}

func client(objects ...runtime.Object) dynamic.Interface {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{discovery.ServicesGVR: "ServiceList"}, objects...)
}

// resolver maps namespace/name to a URL and fails for anything else.
type resolver map[string]string

func (r resolver) ResolveEndpoint(_ context.Context, _ dynamic.Interface, namespace, name string) (string, error) {
	if u, ok := r[namespace+"/"+name]; ok {
		return u, nil
	}
	return "", errors.New("no route")
}

func (s *DiscoverySuite) TestListInstances() {
	ctx := context.Background()
	s.Run("lists labelled Services sorted by namespace then name", func() {
		got, err := discovery.ListInstances(ctx, client(
			service("z", "korrel8r", "korrel8r", port("https", 8443)),
			service("a", "custom", "korrel8r", port("https", 8443)),
			service("a", "other", "other", port("https", 8443)),
		), nil)
		s.Require().NoError(err)
		s.Equal([]discovery.Instance{
			{Namespace: "a", Name: "custom", URL: "https://custom.a.svc:8443"},
			{Namespace: "z", Name: "korrel8r", URL: "https://korrel8r.z.svc:8443"},
		}, got)
	})
	s.Run("always uses https", func() {
		got, err := discovery.ListInstances(ctx, client(service("a", "k", "korrel8r", port("http", 8080))), nil)
		s.Require().NoError(err)
		s.Equal("https://k.a.svc:8080", got[0].URL)
	})
	s.Run("Service with zero or several ports and no Route is skipped", func() {
		got, err := discovery.ListInstances(ctx, client(
			service("a", "none", "korrel8r"),
			service("a", "two", "korrel8r", port("a", 1), port("b", 2)),
			service("a", "ok", "korrel8r", port("https", 8443)),
		), nil)
		s.Require().NoError(err)
		s.Equal([]discovery.Instance{{Namespace: "a", Name: "ok", URL: "https://ok.a.svc:8443"}}, got)
	})
	s.Run("resolver URL wins", func() {
		got, err := discovery.ListInstances(ctx, client(service("a", "k", "korrel8r", port("https", 8443))),
			resolver{"a/k": "https://k.apps.example"})
		s.Require().NoError(err)
		s.Equal("https://k.apps.example", got[0].URL)
	})
	s.Run("resolver error falls back to .svc URL", func() {
		got, err := discovery.ListInstances(ctx, client(service("a", "k", "korrel8r", port("https", 8443))), resolver{})
		s.Require().NoError(err)
		s.Equal("https://k.a.svc:8443", got[0].URL)
	})
	s.Run("multi-port Service with Route is listed", func() {
		got, err := discovery.ListInstances(ctx, client(service("a", "k", "korrel8r", port("a", 1), port("b", 2))),
			resolver{"a/k": "https://k.apps.example"})
		s.Require().NoError(err)
		s.Equal("https://k.apps.example", got[0].URL)
	})
	s.Run("empty cluster", func() {
		got, err := discovery.ListInstances(ctx, client(), nil)
		s.Require().NoError(err)
		s.Empty(got)
	})
}
