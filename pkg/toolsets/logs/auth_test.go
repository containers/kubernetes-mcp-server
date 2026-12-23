package logs_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/logs"
	"github.com/stretchr/testify/suite"
	"k8s.io/client-go/rest"
)

type AuthSuite struct {
	suite.Suite
}

func TestAuth(t *testing.T) {
	suite.Run(t, new(AuthSuite))
}

type emptyRequest struct{}

func (emptyRequest) GetArguments() map[string]any { return nil }

func (s *AuthSuite) TestLokiReceivesSelectedToken() {
	received := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, `{"status":"success","data":["namespace"]}`)
	}))
	s.T().Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})

	for _, test := range []struct {
		name, incoming, expected string
		mode                     auth.AuthMode
	}{
		{name: "header uses original token", mode: auth.AuthModeHeader, incoming: "original", expected: "Bearer original"},
		{name: "kubeconfig uses derived token", mode: auth.AuthModeKubeConfig, incoming: "original", expected: "Bearer exchanged"},
		{name: "missing header does not select derived identity", mode: auth.AuthModeHeader},
	} {
		s.Run(test.name, func() {
			cfg := config.BaseDefault()
			ctx := toolcfg.With(s.T().Context(), logs.ToolsetName, &logs.Config{LokiURL: server.URL, AuthMode: test.mode})
			if test.incoming != "" {
				ctx = context.WithValue(ctx, kubernetes.OAuthAuthorizationHeader, "Bearer "+test.incoming)
			}
			client, err := kubernetes.NewKubernetes(ctx, cfg, nil, &rest.Config{
				Host: "https://kubernetes.example", BearerToken: "exchanged",
				TLSClientConfig: rest.TLSClientConfig{CAData: ca},
			})
			s.Require().NoError(err)

			params := api.ToolHandlerParams{Context: ctx, Config: cfg, KubernetesClient: client, Request: emptyRequest{}}
			result := s.labelNames(params)
			s.Require().NoError(result.Error)
			s.Equal(test.expected, <-received)
		})
	}
}

func (s *AuthSuite) labelNames(params api.ToolHandlerParams) *api.ToolCallResult {
	for _, tool := range (&logs.Toolset{}).GetTools(params.Context, api.ToolsetContext{Config: params.Config}) {
		if tool.Tool.Name == "loki_label_names" {
			result, err := tool.Handler(params)
			s.Require().NoError(err)
			return result
		}
	}
	s.FailNow("loki_label_names not registered")
	return nil
}
