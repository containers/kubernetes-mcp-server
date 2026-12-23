package core_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"k8s.io/client-go/kubernetes"
	corev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/core"
)

type podLogWindowSuite struct{ suite.Suite }

type logRequest map[string]any

func (r logRequest) GetArguments() map[string]any { return r }

type logClient struct {
	api.KubernetesClient
	client kubernetes.Interface
}

func (c logClient) CoreV1() corev1.CoreV1Interface      { return c.client.CoreV1() }
func (c logClient) NamespaceOrDefault(ns string) string { return ns }

func TestPodLogWindow(t *testing.T) { suite.Run(t, new(podLogWindowSuite)) }

func (s *podLogWindowSuite) TestWindowAndLegacy() {
	type request struct {
		method, path string
		query        url.Values
	}
	requests := make(chan request, 4)
	const first = "2026-12-09T15:00:00.000000002+03:00 first\n"
	const last = "2026-12-09T12:04:59.999999999Z last\n"
	const final = "2026-12-09T12:04:59.999999999Z final"
	const legacy = "legacy log\n"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- request{r.Method, r.URL.Path, r.URL.Query()}
		if r.URL.Query().Get("timestamps") != "true" {
			_, _ = io.WriteString(w, legacy)
			return
		}
		if strings.Contains(r.URL.Path, "/large-pod/") {
			_, _ = io.WriteString(w, first+"2026-12-09T12:01:00Z "+strings.Repeat("x", 64<<10)+"\n")
			return
		}
		if strings.Contains(r.URL.Path, "/unterminated-pod/") {
			_, _ = io.WriteString(w, first+final)
			return
		}
		_, _ = io.WriteString(w, "2026-12-09T12:00:00.000000001Z before\n"+first+last+
			"2026-12-09T12:05:00Z after\n")
	}))
	defer server.Close()
	client, err := kubernetes.NewForConfigAndClient(&rest.Config{Host: server.URL}, server.Client())
	s.Require().NoError(err)

	ctx := s.T().Context()
	for _, tool := range new(core.Toolset).GetTools(ctx, api.ToolsetContext{}) {
		if tool.Tool.Name != "pods_log" {
			continue
		}
		callWithContext := func(callCtx context.Context, args logRequest) *api.ToolCallResult {
			result, err := tool.Handler(api.ToolHandlerParams{
				Context: callCtx, KubernetesClient: logClient{client: client}, Request: args,
			})
			s.Require().NoError(err)
			return result
		}
		call := func(args logRequest) *api.ToolCallResult { return callWithContext(ctx, args) }
		params := logRequest{"namespace": "test-ns", "name": "example-pod", "container": "app"}
		params["from"] = "2026-12-09T12:00:00.000000002Z"
		params["to"] = "2026-12-09T12:05:00Z"
		params["previous"] = true
		result := call(params)
		s.Require().NoError(result.Error)
		s.Contains(result.Content, first+last)
		s.NotContains(result.Content, " before")
		s.NotContains(result.Content, " after")
		s.Require().Len(requests, 1)
		got := <-requests
		s.Equal(http.MethodGet, got.method)
		s.Equal("/api/v1/namespaces/test-ns/pods/example-pod/log", got.path)
		s.Equal("2026-12-09T12:00:00Z", got.query.Get("sinceTime"))
		s.Equal("true", got.query.Get("previous"))
		s.Equal("app", got.query.Get("container"))
		s.Equal("65537", got.query.Get("limitBytes"))
		s.Empty(got.query.Get("tailLines"))

		params["name"] = "unterminated-pod"
		result = call(params)
		s.Require().NoError(result.Error)
		s.Contains(result.Content, first+final)
		s.NotContains(result.Content, "[truncated:")
		s.Require().Len(requests, 1)
		<-requests

		limited := callWithContext(api.WithResultBudget(ctx, int64(len(result.Content)-1)), params)
		s.Require().NoError(limited.Error)
		s.Contains(limited.Content, first)
		s.NotContains(limited.Content, "2026-12-09T12:04:59.999999999Z")
		s.True(strings.HasSuffix(limited.Content, api.ResultTruncationNotice))
		s.Require().Len(requests, 1)
		<-requests

		params["name"] = "large-pod"
		result = call(params)
		s.Require().NoError(result.Error)
		s.Contains(result.Content, "[truncated:")
		s.Contains(result.Content, first)
		s.NotContains(result.Content, "2026-12-09T12:01:00Z")
		s.Require().Len(requests, 1)
		<-requests

		params["to"] = "2026-12-09T14:00:00Z"
		s.Require().Error(call(params).Error)
		s.Empty(requests)
		delete(params, "to")
		s.Require().Error(call(params).Error)
		s.Empty(requests)
		params["to"] = "2026-12-09T12:05:00Z"
		delete(params, "container")
		s.Require().Error(call(params).Error)
		s.Empty(requests)
		delete(params, "from")
		delete(params, "to")
		params["container"] = "app"
		params["tail"] = 17
		result = call(params)
		s.Require().NoError(result.Error)
		s.Equal(legacy, result.Content)
		s.Require().Len(requests, 1)
		got = <-requests
		s.Equal("17", got.query.Get("tailLines"))
		s.Empty(got.query.Get("timestamps"))
		return
	}
	s.FailNow("pods_log missing from core toolset")
}
