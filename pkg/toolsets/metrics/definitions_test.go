package metrics

import (
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/suite"
)

type DefinitionsSuite struct {
	suite.Suite
}

func (s *DefinitionsSuite) TestClusterAware() {
	s.Run("Prometheus query tools are cluster-aware", func() {
		for _, init := range []func() api.ServerTool{
			initListMetrics, initExecuteInstantQuery, initExecuteRangeQuery,
			initGetLabelNames, initGetLabelValues, initGetSeries,
		} {
			tool := init()
			s.Run(tool.Tool.Name, func() {
				s.True(tool.IsClusterAware())
			})
		}
	})
	s.Run("chart, alert and silence tools are not cluster-aware", func() {
		for _, init := range []func() api.ServerTool{
			initShowTimeseries, initGetAlerts, initGetSilences,
			initCreateSilence, initUpdateSilence, initDeleteSilence,
		} {
			tool := init()
			s.Run(tool.Tool.Name, func() {
				s.False(tool.IsClusterAware())
			})
		}
	})
}

func (s *DefinitionsSuite) TestExecuteRangeQueryOwnsItsProperties() {
	s.Run("adding a property does not change the shared parameters", func() {
		initExecuteRangeQuery().Tool.InputSchema.Properties["context"] = &jsonschema.Schema{Type: "string"}
		s.NotContains(rangeQueryParams, "context")
	})
}

func TestDefinitions(t *testing.T) {
	suite.Run(t, new(DefinitionsSuite))
}
