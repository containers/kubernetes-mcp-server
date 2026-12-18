package mcp

import (
	"fmt"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
	_ "github.com/containers/kubernetes-mcp-server/pkg/kiali"
	"github.com/containers/kubernetes-mcp-server/pkg/netobserv"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/alertmanagement"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/logs"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/metrics"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/traces"
	"github.com/stretchr/testify/suite"
)

type BackendConfigSuite struct {
	suite.Suite
}

func (s *BackendConfigSuite) TestConfiguredURLsAtLoadTime() {
	fields := []struct {
		toolset   string
		field     string
		extra     string
		httpsOnly bool
	}{
		{toolset: "kiali", field: "url", extra: "insecure = true"},
		{toolset: netobserv.ToolsetConfigKey, field: "url"},
		{toolset: metrics.ToolsetName, field: "prometheus_url"},
		{toolset: metrics.ToolsetName, field: "alertmanager_url"},
		{toolset: alertmanagement.ToolsetName, field: "management_api_url", httpsOnly: true},
		{toolset: logs.ToolsetName, field: "loki_url"},
		{toolset: traces.ToolsetName, field: "tempo_url"},
	}
	invalid := []struct {
		name string
		url  string
	}{
		{"query", "https://backend.example/api?token=top-secret"},
		{"empty query", "https://backend.example/api?"},
		{"fragment", "https://backend.example/api#fragment"},
		{"empty fragment", "https://backend.example/api#"},
		{"userinfo", "https://user:top-secret@backend.example/api"},
		{"malformed URL with credentials", "https://user:top-secret@backend.example:invalid/api"},
		{"unsupported scheme", "ftp://backend.example/api"},
		{"invalid port", "https://backend.example:65536/api"},
		{"path traversal", "https://backend.example/api/%2e%2e/other"},
	}

	for _, field := range fields {
		s.Run(field.toolset+"/"+field.field, func() {
			load := func(raw string) (*config.Config, error) {
				return config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(
					"[toolset_configs.%q]\n%s = %q\n%s\n", field.toolset, field.field, raw, field.extra)))
			}

			for _, raw := range []string{"", "https://backend.example/api/tenant"} {
				s.Run("accepts "+raw, func() {
					_, err := load(raw)
					s.NoError(err)
				})
			}
			s.Run("HTTP URL policy", func() {
				_, err := load("http://backend.example:8080/api/tenant")
				if field.httpsOnly {
					s.ErrorContains(err, "HTTP backend requires insecure transport permission")
				} else {
					s.NoError(err)
				}
			})
			s.Run("accepts omitted URL", func() {
				_, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(
					"[toolset_configs.%q]\n%s\n", field.toolset, field.extra)))
				s.NoError(err)
			})

			for _, tc := range invalid {
				s.Run("rejects "+tc.name, func() {
					cfg, err := load(tc.url)
					s.Require().Error(err)
					s.Nil(cfg)
					s.Contains(err.Error(), field.field)
					s.NotContains(err.Error(), "top-secret")
				})
			}
		})
	}
}

func (s *BackendConfigSuite) TestAlertManagementRequiresHTTPSAtLoadTime() {
	for _, requireTLS := range []bool{false, true} {
		s.Run(fmt.Sprintf("require_tls=%t", requireTLS), func() {
			_, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
				require_tls = %t
				[toolset_configs.%q]
				management_api_url = "http://management.example/api"
			`, requireTLS, alertmanagement.ToolsetName)), config.WithBaseDefault())
			s.Require().Error(err)
			s.Contains(err.Error(), "management_api_url")
			s.Contains(err.Error(), "HTTP backend requires insecure transport permission")
		})
	}
}

func TestBackendConfigSuite(t *testing.T) {
	suite.Run(t, new(BackendConfigSuite))
}
