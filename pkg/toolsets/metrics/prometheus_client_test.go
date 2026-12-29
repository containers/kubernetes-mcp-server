package metrics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
)

var _ interface{ PrometheusURL() (string, error) } = (*kubernetes.Kubernetes)(nil)

type mockKubernetesClient struct {
	api.KubernetesClient
	restConfig       *rest.Config
	prometheusURL    string
	prometheusURLErr error
}

func (m *mockKubernetesClient) PrometheusURL() (string, error) {
	return m.prometheusURL, m.prometheusURLErr
}

func (m *mockKubernetesClient) RESTConfig() *rest.Config {
	return m.restConfig
}

type mockToolCallRequest struct {
	arguments map[string]any
}

func (m *mockToolCallRequest) GetArguments() map[string]any {
	return m.arguments
}

func newTestParams(ctx context.Context, restConfig *rest.Config, cfg *Config) api.ToolHandlerParams {
	if cfg != nil {
		ctx = toolcfg.With(ctx, ToolsetName, cfg)
	}
	return api.ToolHandlerParams{
		Context:          ctx,
		KubernetesClient: &mockKubernetesClient{restConfig: restConfig},
		Request:          &mockToolCallRequest{},
	}
}

func TestGetConfig_DefaultAuthMode(t *testing.T) {
	params := newTestParams(context.Background(), &rest.Config{}, nil)
	cfg := getConfig(params)
	if cfg.GetAuthMode() != auth.AuthModeHeader {
		t.Errorf("expected default auth mode %q, got %q", auth.AuthModeHeader, cfg.GetAuthMode())
	}
}

func TestGetConfig_CustomAuthMode(t *testing.T) {
	cfg := &Config{AuthMode: auth.AuthModeKubeConfig}
	params := newTestParams(context.Background(), &rest.Config{}, cfg)
	got := getConfig(params)
	if got.GetAuthMode() != auth.AuthModeKubeConfig {
		t.Errorf("expected auth mode %q, got %q", auth.AuthModeKubeConfig, got.GetAuthMode())
	}
}

// newRecordingServer returns a Prometheus stub and a function that returns the request paths it got.
func newRecordingServer(t *testing.T) (*httptest.Server, func() []string) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":["up"]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return paths
	}
}

func listMetricsWithURLs(t *testing.T, clusterURL, tomlURL string) {
	t.Helper()
	params := newTestParams(context.Background(), &rest.Config{}, &Config{PrometheusURL: tomlURL})
	params.Config = &config.Config{}
	params.KubernetesClient = &mockKubernetesClient{restConfig: &rest.Config{}, prometheusURL: clusterURL}
	client, err := getPromClient(params)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if _, err = client.ListMetrics(context.Background(), ".*"); err != nil {
		t.Fatalf("list metrics: %v", err)
	}
}

func TestGetPromClient_ClusterURLWins(t *testing.T) {
	cluster, clusterPaths := newRecordingServer(t)
	toml, tomlPaths := newRecordingServer(t)

	listMetricsWithURLs(t, cluster.URL+"/thanos", toml.URL)

	if got := tomlPaths(); len(got) != 0 {
		t.Errorf("expected no request to the TOML server, got %v", got)
	}
	got := clusterPaths()
	if len(got) == 0 {
		t.Fatal("expected a request to the cluster server, got none")
	}
	for _, path := range got {
		if !strings.HasPrefix(path, "/thanos/api/v1/") {
			t.Errorf("expected path under /thanos/api/v1/, got %q", path)
		}
	}
}

func TestGetPromClient_NoClusterURL(t *testing.T) {
	toml, tomlPaths := newRecordingServer(t)

	listMetricsWithURLs(t, "", toml.URL)

	if len(tomlPaths()) == 0 {
		t.Error("expected a request to the TOML server, got none")
	}
}

func TestGetPromClient_InvalidClusterURL(t *testing.T) {
	toml, tomlPaths := newRecordingServer(t)
	params := newTestParams(context.Background(), &rest.Config{}, &Config{PrometheusURL: toml.URL})
	params.Config = &config.Config{}
	params.KubernetesClient = &mockKubernetesClient{restConfig: &rest.Config{}, prometheusURLErr: errors.New("invalid prometheusURL")}

	if _, err := getPromClient(params); err == nil || !strings.Contains(err.Error(), "invalid prometheusURL") {
		t.Fatalf("expected the cluster URL error, got %v", err)
	}
	if got := tomlPaths(); len(got) != 0 {
		t.Errorf("expected no fallback to the TOML server, got %v", got)
	}
}
