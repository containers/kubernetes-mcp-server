package mcp

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/suite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
)

type KubevirtPromptFilteringSuite struct {
	suite.Suite
	mockServer *test.MockServer
}

func (s *KubevirtPromptFilteringSuite) SetupTest() {
	s.mockServer = test.NewMockServer()
}

func (s *KubevirtPromptFilteringSuite) TearDownTest() {
	s.mockServer.Close()
}

func (s *KubevirtPromptFilteringSuite) promptNames(enabled bool) []string {
	cfg, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		toolsets = ["kubevirt"]
		enable_target_compatibility_tool_filters = %t
	`, enabled)), config.WithBaseDefault())
	s.Require().NoError(err)
	cfg.KubeConfig.SetForTest(s.mockServer.KubeconfigFile(s.T()))

	provider, err := kubernetes.NewProvider(s.T().Context(), cfg)
	s.Require().NoError(err)
	s.T().Cleanup(provider.Close)
	server, err := NewServer(s.T().Context(), Configuration{Config: cfg}, provider)
	s.Require().NoError(err)
	s.T().Cleanup(server.Close)
	client := test.NewMcpClient(s.T(), server.ServeHTTP())
	s.T().Cleanup(client.Close)

	prompts, err := client.Session.ListPrompts(s.T().Context(), nil)
	s.Require().NoError(err)
	names := make([]string, 0, len(prompts.Prompts))
	for _, prompt := range prompts.Prompts {
		names = append(names, prompt.Name)
	}
	return names
}

func (s *KubevirtPromptFilteringSuite) TestAvailability() {
	for _, tc := range []struct {
		name      string
		enabled   bool
		installed bool
		available bool
	}{
		{name: "enabled without KubeVirt", enabled: true},
		{name: "enabled with KubeVirt", enabled: true, installed: true, available: true},
		{name: "disabled without KubeVirt", available: true},
	} {
		s.Run(tc.name, func() {
			s.mockServer.ResetHandlers()
			var resources []metav1.APIResourceList
			if tc.installed {
				resources = append(resources, metav1.APIResourceList{
					GroupVersion: "kubevirt.io/v1",
					APIResources: []metav1.APIResource{{Name: "virtualmachines", Kind: "VirtualMachine", Namespaced: true}},
				})
			}
			s.mockServer.Handle(test.NewDiscoveryClientHandler(resources...))
			names := s.promptNames(tc.enabled)
			for _, name := range []string{"vm-troubleshoot", "windows-golden-image"} {
				if tc.available {
					s.Contains(names, name)
				} else {
					s.NotContains(names, name)
				}
			}
		})
	}
}

func TestKubevirtPromptFiltering(t *testing.T) {
	suite.Run(t, new(KubevirtPromptFilteringSuite))
}
