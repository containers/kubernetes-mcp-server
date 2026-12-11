package korrel8r_test

import (
	"encoding/json"
	"net/http/httptest"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	adapter "github.com/containers/kubernetes-mcp-server/pkg/toolsets/korrel8r"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type listInstancesOutput struct {
	Instances []discovery.Instance `json:"instances"`
}

// listInstances calls korrel8r_list_instances and decodes its structured output.
func (s *Suite) listInstances(params api.ToolHandlerParams) (listInstancesOutput, error) {
	result, err := s.toolOf(&adapter.Toolset{}, "korrel8r_list_instances").Handler(params)
	s.Require().NoError(err)
	if result.Error != nil {
		return listInstancesOutput{}, result.Error
	}
	b, err := json.Marshal(result.StructuredContent)
	s.Require().NoError(err)
	var out listInstancesOutput
	s.Require().NoError(json.Unmarshal(b, &out))
	return out, nil
}

func (s *Suite) TestListInstancesTool() {
	a, b := domainServer("A"), domainServer("B")
	defer a.Close()
	defer b.Close()
	servers := []*httptest.Server{a, b}
	ctx := s.T().Context()

	s.Run("is read-only and takes no arguments", func() {
		t := s.toolOf(&adapter.Toolset{}, "korrel8r_list_instances")
		s.True(*t.Tool.Annotations.ReadOnlyHint)
		s.Empty(t.Tool.InputSchema.Properties)
		s.Equal(discoveryRBAC, t.RBAC)
		s.False(t.IsClusterAware())
	})
	s.Run("lists instances sorted by namespace and name", func() {
		kube := newDiscoveryKube(servers,
			korrel8rService("ns2", "b", 1), routeTo("ns2", "b", b),
			korrel8rService("ns1", "a", 1), routeTo("ns1", "a", a))
		out, err := s.listInstances(s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Equal([]discovery.Instance{
			{Namespace: "ns1", Name: "a", URL: a.URL},
			{Namespace: "ns2", Name: "b", URL: b.URL},
		}, out.Instances)
	})
	s.Run("lists none", func() {
		out, err := s.listInstances(s.discoveryParams(ctx, newDiscoveryKube(servers), "", nil))
		s.Require().NoError(err)
		s.Empty(out.Instances)
	})
	s.Run("skips Services without a usable URL", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "two", 2))
		out, err := s.listInstances(s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Empty(out.Instances)
	})
}

func (s *Suite) TestListInstancesStaleCall() {
	a := domainServer("A")
	defer a.Close()
	params := s.discoveryParams(s.T().Context(), newDiscoveryKube([]*httptest.Server{a}), a.URL, nil)
	_, err := s.listInstances(params)
	s.EqualError(err, "korrel8r: instance is fixed by server configuration (url)")
}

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
		s.EqualError(err, "korrel8r: 2 korrel8r instances found; pass korrel8rNamespace and korrel8rName to choose one (see korrel8r_list_instances):\n"+
			"  ns1/a  "+a.URL+"\n  ns2/b  "+b.URL)
	})
	two := func() *discoveryKube {
		return newDiscoveryKube(servers,
			korrel8rService("ns1", "a", 1), routeTo("ns1", "a", a),
			korrel8rService("ns2", "b", 1), routeTo("ns2", "b", b))
	}
	// Upstream rejects unknown arguments, so these calls also show that the
	// instance arguments are not forwarded.
	s.Run("instance arguments choose an instance", func() {
		ts, kube := &adapter.Toolset{}, two()
		text, err := s.listDomains(ts, s.discoveryParams(ctx, kube, "", instanceArgs("ns2", "b")))
		s.Require().NoError(err)
		s.Contains(text, `"B"`)
		text, err = s.listDomains(ts, s.discoveryParams(ctx, kube, "", instanceArgs("ns1", "a")))
		s.Require().NoError(err)
		s.Contains(text, `"A"`, "each call chooses independently")
		_, err = s.listDomains(ts, s.discoveryParams(ctx, kube, "", nil))
		s.ErrorContains(err, "2 korrel8r instances found", "no choice is remembered")
	})
	s.Run("instance arguments with a single instance", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "a", 1), routeTo("ns", "a", a))
		text, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", instanceArgs("ns", "a")))
		s.Require().NoError(err)
		s.Contains(text, `"A"`)
	})
	s.Run("unknown instance", func() {
		_, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, two(), "", instanceArgs("ns1", "missing")))
		s.EqualError(err, "korrel8r: instance ns1/missing not found; available instances:\n"+
			"  ns1/a  "+a.URL+"\n  ns2/b  "+b.URL)
	})
	s.Run("instance without a usable URL", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "two", 2))
		_, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", instanceArgs("ns", "two")))
		s.EqualError(err, "korrel8r: instance ns/two not found; available instances:\n  (none)")
	})
	s.Run("namespace and name required together", func() {
		for _, args := range []map[string]any{{"korrel8rNamespace": "ns1"}, {"korrel8rName": "a"}} {
			_, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, two(), "", args))
			s.EqualError(err, "korrel8r: korrel8rNamespace and korrel8rName must be provided together")
		}
	})
	// Arguments from a tool list fetched before a reload set url.
	s.Run("configured url ignores stale instance arguments", func() {
		text, err := s.listDomains(&adapter.Toolset{}, s.discoveryParams(ctx, two(), a.URL, instanceArgs("ns2", "b")))
		s.Require().NoError(err)
		s.Contains(text, `"A"`)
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

func instanceArgs(namespace, name string) map[string]any {
	return map[string]any{"korrel8rNamespace": namespace, "korrel8rName": name}
}
