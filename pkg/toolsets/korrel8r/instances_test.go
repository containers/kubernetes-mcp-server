package korrel8r_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	adapter "github.com/containers/kubernetes-mcp-server/pkg/toolsets/korrel8r"
)

type instance struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	URL       string `json:"url"`
}

type instancesOutput struct {
	Instances []instance `json:"instances"`
	Selected  *instance  `json:"selected"`
}

// instances calls korrel8r_instances and decodes its structured output.
func (s *Suite) instances(ts *adapter.Toolset, params api.ToolHandlerParams) (instancesOutput, error) {
	result, err := s.toolOf(ts, "korrel8r_instances").Handler(params)
	s.Require().NoError(err)
	if result.Error != nil {
		return instancesOutput{}, result.Error
	}
	b, err := json.Marshal(result.StructuredContent)
	s.Require().NoError(err)
	var out instancesOutput
	s.Require().NoError(json.Unmarshal(b, &out))
	return out, nil
}

func (s *Suite) hasInstancesTool(tc api.ToolsetContext) bool {
	for _, t := range (&adapter.Toolset{}).GetTools(s.T().Context(), tc) {
		if t.Tool.Name == "korrel8r_instances" {
			return true
		}
	}
	return false
}

func (s *Suite) TestInstancesTool() {
	a, b := domainServer("A"), domainServer("B")
	defer a.Close()
	defer b.Close()
	servers := []*httptest.Server{a, b}
	ctx := s.T().Context()
	two := func() *discoveryKube {
		return newDiscoveryKube(servers,
			korrel8rService("ns1", "a", 1), routeTo("ns1", "a", a),
			korrel8rService("ns2", "b", 1), routeTo("ns2", "b", b))
	}
	sel := func(namespace, name string) map[string]any {
		return map[string]any{"namespace": namespace, "name": name}
	}

	s.Run("hidden when url configured", func() {
		cfg, err := config.ReadToml(ctx, []byte(fmt.Sprintf("[toolset_configs.\"observability/korrel8r\"]\nurl = %q\n", a.URL)), config.WithBaseDefault())
		s.Require().NoError(err)
		s.False(s.hasInstancesTool(api.ToolsetContext{Config: cfg}))
		s.True(s.hasInstancesTool(api.ToolsetContext{}))
		s.True(s.hasInstancesTool(api.ToolsetContext{Config: config.BaseDefault()}))
	})
	s.Run("is read-only for the cluster", func() {
		for _, t := range (&adapter.Toolset{}).GetTools(ctx, api.ToolsetContext{}) {
			if t.Tool.Name == "korrel8r_instances" {
				s.True(*t.Tool.Annotations.ReadOnlyHint, "read-only servers must still offer it")
			}
		}
	})
	s.Run("hidden in stateless mode", func() {
		cfg := config.BaseDefault()
		cfg.Stateless.SetForTest(true)
		s.False(s.hasInstancesTool(api.ToolsetContext{Config: cfg}))
	})
	s.Run("stateless mode points several instances to url", func() {
		params := s.discoveryParams(ctx, two(), "", nil)
		params.Config.Stateless.SetForTest(true)
		_, err := s.listDomains(&adapter.Toolset{}, params)
		s.Require().Error(err)
		s.Contains(err.Error(), "2 korrel8r instances found")
		s.Contains(err.Error(), "stateless")
		s.Contains(err.Error(), `set [toolset_configs."observability/korrel8r"].url`)
		s.NotContains(err.Error(), "korrel8r_instances")
	})
	s.Run("stateless mode rejects selection", func() {
		params := s.discoveryParams(ctx, two(), "", sel("ns2", "b"))
		params.Config.Stateless.SetForTest(true)
		_, err := s.instances(&adapter.Toolset{}, params)
		s.EqualError(err, "korrel8r: instance selection is not available in stateless mode")
	})
	s.Run("lists instances and the automatic selection", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "a", 1), routeTo("ns", "a", a))
		out, err := s.instances(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Equal([]instance{{Namespace: "ns", Name: "a", URL: a.URL}}, out.Instances)
		s.Require().NotNil(out.Selected)
		s.Equal(instance{Namespace: "ns", Name: "a", URL: a.URL}, *out.Selected)
	})
	s.Run("lists without selection when several", func() {
		out, err := s.instances(&adapter.Toolset{}, s.discoveryParams(ctx, two(), "", nil))
		s.Require().NoError(err)
		s.Len(out.Instances, 2)
		s.Nil(out.Selected)
	})
	s.Run("selects instance", func() {
		ts, kube := &adapter.Toolset{}, two()
		out, err := s.instances(ts, s.discoveryParams(ctx, kube, "", sel("ns2", "b")))
		s.Require().NoError(err)
		s.Require().NotNil(out.Selected)
		s.Equal(instance{Namespace: "ns2", Name: "b", URL: b.URL}, *out.Selected)
		text, err := s.listDomains(ts, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Contains(text, `"B"`)
		out, err = s.instances(ts, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Equal("b", out.Selected.Name)
	})
	s.Run("selecting again replaces choice", func() {
		ts, kube := &adapter.Toolset{}, two()
		_, err := s.instances(ts, s.discoveryParams(ctx, kube, "", sel("ns2", "b")))
		s.Require().NoError(err)
		_, err = s.instances(ts, s.discoveryParams(ctx, kube, "", sel("ns1", "a")))
		s.Require().NoError(err)
		text, err := s.listDomains(ts, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Contains(text, `"A"`)
	})
	s.Run("rejects unknown instance", func() {
		_, err := s.instances(&adapter.Toolset{}, s.discoveryParams(ctx, two(), "", sel("ns1", "missing")))
		s.EqualError(err, "korrel8r: instance ns1/missing not found; available instances:\n"+
			"  ns1/a  "+a.URL+"\n  ns2/b  "+b.URL)
	})
	s.Run("rejects instance without a usable URL", func() {
		kube := newDiscoveryKube(servers, korrel8rService("ns", "two", 2))
		_, err := s.instances(&adapter.Toolset{}, s.discoveryParams(ctx, kube, "", sel("ns", "two")))
		s.EqualError(err, "korrel8r: instance ns/two not found; available instances:\n  (none)")
	})
	s.Run("requires both namespace and name", func() {
		_, err := s.instances(&adapter.Toolset{}, s.discoveryParams(ctx, two(), "", map[string]any{"namespace": "ns1"}))
		s.EqualError(err, "korrel8r: namespace and name must be provided together")
	})
	s.Run("configured url rejects stale calls", func() {
		ts, kube := &adapter.Toolset{}, two()
		_, err := s.instances(ts, s.discoveryParams(ctx, kube, a.URL, sel("ns2", "b")))
		s.EqualError(err, "korrel8r: instance is fixed by server configuration (url)")
		out, err := s.instances(ts, s.discoveryParams(ctx, kube, "", nil))
		s.Require().NoError(err)
		s.Nil(out.Selected, "no choice was stored")
	})
}
