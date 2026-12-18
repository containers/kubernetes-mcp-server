package logs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
)

type mockKubernetesClient struct {
	api.KubernetesClient
	restConfig    *rest.Config
	dynamicClient *dynamicfake.FakeDynamicClient
}

func (m *mockKubernetesClient) RESTConfig() *rest.Config {
	return m.restConfig
}

func (m *mockKubernetesClient) DynamicClient() dynamic.Interface {
	return m.dynamicClient
}

type mockToolCallRequest struct {
	arguments map[string]any
}

func (m *mockToolCallRequest) GetArguments() map[string]any {
	return m.arguments
}

func newTestParams(t *testing.T, cfg *Config, dynamicClient *dynamicfake.FakeDynamicClient, args map[string]any) api.ToolHandlerParams {
	t.Helper()
	ctx := t.Context()
	if cfg != nil {
		ctx = toolcfg.With(ctx, ToolsetName, cfg)
	}
	return api.ToolHandlerParams{
		Context:          ctx,
		Config:           config.BaseDefault(),
		KubernetesClient: &mockKubernetesClient{restConfig: &rest.Config{}, dynamicClient: dynamicClient},
		Request:          &mockToolCallRequest{arguments: args},
	}
}

func handlerParams(t *testing.T, lokiURL string, args map[string]any) api.ToolHandlerParams {
	t.Helper()
	return newTestParams(t, &Config{LokiURL: lokiURL, Insecure: true}, nil, args)
}

func lokiServer(t *testing.T, responses map[string]mockResponse) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for pattern, resp := range responses {
			if pathMatchesLoki(r.URL.Path, pattern) {
				if resp.err != "" {
					http.Error(w, resp.err, http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := fmt.Fprint(w, resp.body); err != nil {
					t.Errorf("write Loki response: %v", err)
				}
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type mockResponse struct {
	body string
	err  string
}

func pathMatchesLoki(actual, pattern string) bool {
	switch pattern {
	case "labels":
		return actual == "/loki/api/v1/labels"
	case "label_values":
		return len(actual) > len("/loki/api/v1/label/") && actual != "/loki/api/v1/labels"
	case "query_range":
		return actual == "/loki/api/v1/query_range"
	}
	return false
}

func TestLabelValuesHandlerRequiresLabel(t *testing.T) {
	srv := lokiServer(t, nil)
	result, err := labelValuesHandler(handlerParams(t, srv.URL, map[string]any{}))
	require.NoError(t, err)
	require.Error(t, result.Error)
}

func TestQueryRangeHandlerDefaults(t *testing.T) {
	srv := lokiServer(t, map[string]mockResponse{
		"query_range": {body: `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"namespace":"default"},"values":[["1000000000","line1"]]}]}}`},
	})
	result, err := queryRangeHandler(handlerParams(t, srv.URL, map[string]any{
		"query": `{namespace="default"}`,
	}))
	require.NoError(t, err)
	require.NoError(t, result.Error)
	output := result.StructuredContent.(QueryRangeOutput)
	require.Equal(t, "streams", output.ResultType)
}

func TestQueryRangeHandler_BackendCap(t *testing.T) {
	const body = `{"status":"success","data":{"resultType":"streams","result":[]}}`
	srv := lokiServer(t, map[string]mockResponse{
		"query_range": {body: body},
	})
	params := handlerParams(t, srv.URL, map[string]any{"query": `{job="x"}`})
	params.Config.MaxBackendResponseBytes.SetForTest(int64(len(body) - 1))

	result, err := queryRangeHandler(params)
	require.NoError(t, err)
	require.ErrorContains(t, result.Error, "max_backend_response_bytes")
}
