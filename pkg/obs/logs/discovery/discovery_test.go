package discovery

import (
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
)

func TestGatewayService(t *testing.T) {
	tests := []struct {
		namespace, stack, mode, want string
	}{
		{
			namespace: "obs-mcp-loki",
			stack:     "obs-mcp-loki",
			mode:      "openshift-network",
			want:      "https://obs-mcp-loki-gateway-http.obs-mcp-loki.svc.cluster.local:8080/api/logs/v1",
		},
		{
			namespace: "monitoring",
			stack:     "lokistack",
			mode:      "passthrough",
			want:      "http://lokistack-gateway-http.monitoring.svc.cluster.local:8080",
		},
		{
			namespace: "logging",
			stack:     "logging-loki",
			mode:      "",
			want:      "http://logging-loki-gateway-http.logging.svc.cluster.local:8080",
		},
	}
	for _, tt := range tests {
		t.Run(tt.mode+"/"+tt.stack, func(t *testing.T) {
			target, err := (backend.Policy{AllowedNamespaces: []string{tt.namespace}, AllowInsecure: true}).Resolve(t.Context(), GatewayService(tt.namespace, tt.stack, tt.mode))
			if err != nil {
				t.Fatal(err)
			}

			if target.URL() != tt.want {
				t.Fatalf("got %q, want %q", target.URL(), tt.want)
			}
		})
	}
}
