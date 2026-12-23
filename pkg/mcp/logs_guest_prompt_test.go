package mcp

import (
	"strings"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/logs"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/suite"
)

type LogsGuestPromptSuite struct {
	BaseMcpSuite
	originalToolsets []api.Toolset
}

func (s *LogsGuestPromptSuite) SetupTest() {
	s.BaseMcpSuite.SetupTest()
	s.originalToolsets = toolsets.Toolsets()
}

func (s *LogsGuestPromptSuite) TearDownTest() {
	s.BaseMcpSuite.TearDownTest()
	toolsets.Clear()
	for _, toolset := range s.originalToolsets {
		toolsets.Register(toolset)
	}
}

func (s *LogsGuestPromptSuite) TestGuestInvestigationPrompt() {
	toolsets.Clear()
	toolsets.Register(&logs.Toolset{})

	s.Cfg.Toolsets.SetForTest([]string{"observability/logs"})
	s.InitMcpClient()

	prompts, err := s.ListPrompts()
	s.Require().NoError(err)
	s.Require().NotNil(prompts)

	found := false
	for _, prompt := range prompts.Prompts {
		if prompt.Name == "guest-log-investigation" {
			found = true
			break
		}
	}
	s.True(found, "guest investigation prompt not listed")

	result, err := s.GetPrompt(
		"guest-log-investigation",
		map[string]string{
			"namespace": "production-vms",
			"issue":     "Windows storage reset",
		},
	)

	s.Require().NoError(err)
	s.Require().NotNil(result)
	s.Require().NotEmpty(result.Messages)

	content, ok := result.Messages[0].Content.(*mcp.TextContent)
	s.Require().True(ok)

	for _, expected := range []string{
		"production-vms",
		"Windows storage reset",
		"EventID=129",
		"vm_name",
		"namespace",
		"collector",
	} {
		s.True(
			strings.Contains(content.Text, expected),
			"missing prompt guidance: %s",
			expected,
		)
	}
}

func TestLogsGuestPromptSuite(t *testing.T) {
	suite.Run(t, new(LogsGuestPromptSuite))
}
