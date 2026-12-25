package metrics

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// The queries go through the real Prometheus client: a mocked loader would hide
// a mismatch between the type it returns and the type the handlers expect.
func TestQueryHandlersReturnBackendWarnings(t *testing.T) {
	const warning = "partial response: store 10.0.0.3:10901 unavailable"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body := `{"status":"success","data":["up"]}` // metric names, read by the query validation
		switch r.URL.Path {
		case "/api/v1/query":
			body = `{"status":"success","warnings":["` + warning + `"],"data":{"resultType":"vector","result":[]}}`
		case "/api/v1/query_range":
			body = `{"status":"success","warnings":["` + warning + `"],"data":{"resultType":"matrix","result":[]}}`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	call := func(t *testing.T, handler api.ToolHandlerFunc, args map[string]any) any {
		t.Helper()
		params := newTestParams(t.Context(), &rest.Config{}, &Config{PrometheusURL: srv.URL, Guardrails: "none"})
		params.Config = &config.Config{}
		params.Request = &mockToolCallRequest{arguments: args}
		result, err := handler(params)
		require.NoError(t, err)
		require.NoError(t, result.Error)
		return result.StructuredContent
	}

	t.Run("instant query", func(t *testing.T) {
		output := call(t, executeInstantQueryHandler, map[string]any{"query": "up"})
		require.Equal(t, []string{warning}, output.(InstantQueryOutput).Warnings)
	})
	t.Run("range query", func(t *testing.T) {
		output := call(t, executeRangeQueryHandler, map[string]any{"query": "up", "step": "1m"})
		require.Equal(t, []string{warning}, output.(RangeQueryOutput).Warnings)
	})
}
