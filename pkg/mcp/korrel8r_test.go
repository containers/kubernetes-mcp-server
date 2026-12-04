package mcp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/korrel8r"
	k8rmcp "github.com/korrel8r/korrel8r/pkg/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/suite"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8skubernetes "k8s.io/client-go/kubernetes"
)

type Korrel8rSuite struct {
	BaseMcpSuite
	backend *httptest.Server
}

func TestKorrel8rMCP(t *testing.T) { suite.Run(t, new(Korrel8rSuite)) }

func (s *Korrel8rSuite) SetupTest() {
	s.BaseMcpSuite.SetupTest()
	s.backend = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1alpha1/domains" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"name":"k8s"}]`))
	}))
	kubeConfig := s.Cfg.KubeConfig.Get()
	listOutput := s.Cfg.ListOutput.Get()
	readOnly := s.Cfg.ReadOnly.Get()
	toolsetNames := s.Cfg.Toolsets.Get()
	cfg, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
[toolset_configs."%s"]
url = %q
`, korrel8r.ToolsetName, s.backend.URL)), config.WithBaseDefault())
	s.Require().NoError(err)
	s.Cfg = cfg
	s.Cfg.KubeConfig.SetForTest(kubeConfig)
	s.Cfg.ListOutput.SetForTest(listOutput)
	s.Cfg.ReadOnly.SetForTest(readOnly)
	s.Cfg.Toolsets.SetForTest(append(toolsetNames, korrel8r.ToolsetName))
}

func (s *Korrel8rSuite) TearDownTest() {
	s.BaseMcpSuite.TearDownTest()
	s.backend.Close()
}

func (s *Korrel8rSuite) TestToolsAvailableAndExecutable() {
	s.InitMcpClient()
	tools, err := s.ListTools()
	s.Require().NoError(err)
	korrel8rTools := 0
	for _, tool := range tools.Tools {
		if strings.HasPrefix(tool.Name, "korrel8r_") {
			korrel8rTools++
		}
	}
	s.Equal(len(k8rmcp.ToolNames), korrel8rTools)
	result, err := s.CallTool("korrel8r_list_domains", nil)
	s.Require().NoError(err)
	s.False(result.IsError)
	s.Contains(result.Content[0].(*mcp.TextContent).Text, "k8s")
}

func (s *Korrel8rSuite) TestReadOnlyFiltersConsoleMutation() {
	s.Cfg.ReadOnly.SetForTest(true)
	s.InitMcpClient()
	tools, err := s.ListTools()
	s.Require().NoError(err)
	for _, tool := range tools.Tools {
		s.NotEqual("korrel8r_show_in_console", tool.Name)
	}
	result, err := s.CallTool("korrel8r_list_domains", nil)
	s.Require().NoError(err)
	s.False(result.IsError)
}

func (s *Korrel8rSuite) TestToolFiltering() {
	s.Cfg.EnabledTools.SetForTest([]string{"korrel8r_list_domains"})
	s.InitMcpClient()
	tools, err := s.ListTools()
	s.Require().NoError(err)
	s.Require().Len(tools.Tools, 1)
	s.Equal("korrel8r_list_domains", tools.Tools[0].Name)
	result, err := s.CallTool("korrel8r_list_domains", nil)
	s.Require().NoError(err)
	s.False(result.IsError)
}

func (s *Korrel8rSuite) TestUnconfiguredBackend() {
	cfg := config.BaseDefault()
	cfg.KubeConfig.SetForTest(s.Cfg.KubeConfig.Get())
	cfg.Toolsets.SetForTest(append(cfg.Toolsets.Get(), korrel8r.ToolsetName))
	s.Cfg = cfg
	s.InitMcpClient()
	result, err := s.CallTool("korrel8r_list_domains", nil)
	s.Require().NoError(err)
	s.True(result.IsError)
}

func (s *Korrel8rSuite) TestInstancesHiddenWithURL() {
	s.InitMcpClient()
	tools, err := s.ListTools()
	s.Require().NoError(err)
	for _, tool := range tools.Tools {
		s.NotEqual("korrel8r_instances", tool.Name, "url is configured, so the tool must not be offered")
	}
}

// enableDiscovery enables the toolset without a url, so Korrel8r is discovered.
func (s *Korrel8rSuite) enableDiscovery() {
	kubeConfig := s.Cfg.KubeConfig.Get()
	listOutput := s.Cfg.ListOutput.Get()
	toolsetNames := s.Cfg.Toolsets.Get()
	cfg, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
[toolset_configs."%s"]
use_route = false
`, korrel8r.ToolsetName)), config.WithBaseDefault())
	s.Require().NoError(err)
	s.Cfg = cfg
	s.Cfg.KubeConfig.SetForTest(kubeConfig)
	s.Cfg.ListOutput.SetForTest(listOutput)
	s.Cfg.Toolsets.SetForTest(append(toolsetNames, korrel8r.ToolsetName))
}

// Selecting an instance changes only server-side session state, so read-only
// servers must still offer it; otherwise several instances are a dead end.
func (s *Korrel8rSuite) TestInstancesAvailableInReadOnlyMode() {
	s.enableDiscovery()
	s.Cfg.ReadOnly.SetForTest(true)
	s.InitMcpClient()
	tools, err := s.ListTools()
	s.Require().NoError(err)
	found := false
	for _, tool := range tools.Tools {
		found = found || tool.Name == "korrel8r_instances"
	}
	s.True(found, "korrel8r_instances must be offered in read-only mode")
}

// TestSessionIsolation: one session's choice does not select for another.
func (s *Korrel8rSuite) TestSessionIsolation() {
	s.enableDiscovery()
	s.InitMcpClient()

	// Two Korrel8r Services in the envtest cluster, in namespaces private to
	// this test (ns-1/ns-2 are shared fixtures of other suites).
	kubernetesAdmin := k8skubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	for _, ns := range []string{"korrel8r-mcp-ns-1", "korrel8r-mcp-ns-2"} {
		_, err := kubernetesAdmin.CoreV1().Namespaces().Create(s.T().Context(),
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			err = nil
		}
		s.Require().NoError(err)
		_, err = kubernetesAdmin.CoreV1().Services(ns).Create(s.T().Context(),
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{
				Name:   "korrel8r",
				Labels: map[string]string{"app.kubernetes.io/name": "korrel8r"},
			}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8443}}}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			err = nil
		}
		s.Require().NoError(err)
	}
	s.T().Cleanup(func() {
		for _, ns := range []string{"korrel8r-mcp-ns-1", "korrel8r-mcp-ns-2"} {
			_ = kubernetesAdmin.CoreV1().Namespaces().Delete(s.T().Context(), ns, metav1.DeleteOptions{})
		}
	})

	// Client A selects ns-1.
	result, err := s.CallTool("korrel8r_instances", map[string]any{"namespace": "korrel8r-mcp-ns-1", "name": "korrel8r"})
	s.Require().NoError(err)
	s.Require().False(result.IsError, "selection should succeed: %v", result.Content)

	// Client B, a separate session, sees no selection.
	clientB := test.NewMcpClient(s.T(), s.mcpServer.ServeHTTP())
	defer clientB.Close()
	result, err = clientB.CallTool("korrel8r_instances", nil)
	s.Require().NoError(err)
	s.Require().False(result.IsError)
	s.NotContains(fmt.Sprint(result.Content), `"selected"`, "no instance should be selected for session B")

	result, err = clientB.CallTool("korrel8r_list_domains", nil)
	s.Require().NoError(err)
	s.True(result.IsError)
	var text strings.Builder
	for _, c := range result.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			text.WriteString(t.Text)
		}
	}
	s.Contains(text.String(), "2 korrel8r instances found")
}
