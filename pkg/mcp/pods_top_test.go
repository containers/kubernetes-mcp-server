package mcp

import (
	"encoding/json"
	"net/http"
	"regexp"
	"testing"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config/configtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/suite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type PodsTopSuite struct {
	BaseMcpSuite
	mockServer       *test.MockServer
	discoveryHandler *test.DiscoveryClientHandler
}

func (s *PodsTopSuite) SetupTest() {
	s.BaseMcpSuite.SetupTest()
	s.mockServer = test.NewMockServer()
	s.Cfg.KubeConfig.SetForTest(s.mockServer.KubeconfigFile(s.T()))

	s.discoveryHandler = test.NewDiscoveryClientHandler()
	s.mockServer.Handle(s.discoveryHandler)
}

func (s *PodsTopSuite) TearDownTest() {
	s.BaseMcpSuite.TearDownTest()
	if s.mockServer != nil {
		s.mockServer.Close()
	}
}

func (s *PodsTopSuite) TestPodsTopMetricsUnavailable() {
	s.InitMcpClient()

	s.Run("pods_top with metrics API not available", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{})
		s.NoError(err, "call tool failed %v", err)
		s.Require().NoError(err)
		s.True(result.IsError, "call tool should have returned an error")
		s.Equalf("failed to get pods top: metrics API is not available", result.Content[0].(*mcp.TextContent).Text,
			"call tool returned unexpected content: %s", result.Content[0].(*mcp.TextContent).Text)
	})
}

func (s *PodsTopSuite) TestPodsTopMetricsAvailable() {
	s.discoveryHandler.AddAPIResourceList(metav1.APIResourceList{
		GroupVersion: "metrics.k8s.io/v1beta1",
		APIResources: []metav1.APIResource{
			{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
		},
	})
	s.mockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Pod Metrics from all namespaces
		if req.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods" {
			// Pod Metrics from all namespaces with pod-1 pod name (pod-10 checks the exact-name filter)
			if req.URL.Query().Get("fieldSelector") == "metadata.name=pod-1" {
				_, _ = w.Write([]byte(`{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[` +
					`{"metadata":{"name":"pod-1","namespace":"default"},"containers":[{"name":"container-1","usage":{"cpu":"12m","memory":"24Mi","swap":"36Mi"}}]},` +
					`{"metadata":{"name":"pod-1","namespace":"ns-1"},"containers":[{"name":"container-1","usage":{"cpu":"14m","memory":"28Mi","swap":"42Mi"}}]},` +
					`{"metadata":{"name":"pod-10","namespace":"ns-2"},"containers":[{"name":"container-1","usage":{"cpu":"99m","memory":"99Mi","swap":"99Mi"}}]}` +
					`]}`))
				return
			}
			if req.URL.Query().Get("fieldSelector") == "metadata.name=no-such-pod" {
				_, _ = w.Write([]byte(`{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[]}`))
				return
			}
			if req.URL.Query().Get("labelSelector") == "app=pod-ns-5-42" {
				_, _ = w.Write([]byte(`{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[` +
					`{"metadata":{"name":"pod-ns-5-42","namespace":"ns-5"},"containers":[{"name":"container-1","usage":{"cpu":"42m","memory":"42Mi","swap":"42Mi"}}]}` +
					`]}`))
			} else {
				_, _ = w.Write([]byte(`{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[` +
					`{"metadata":{"name":"pod-1","namespace":"default"},"containers":[{"name":"container-1","usage":{"cpu":"100m","memory":"200Mi","swap":"13Mi"}},{"name":"container-2","usage":{"cpu":"200m","memory":"300Mi","swap":"37Mi"}}]},` +
					`{"metadata":{"name":"pod-2","namespace":"ns-1"},"containers":[{"name":"container-1-ns-1","usage":{"cpu":"300m","memory":"400Mi","swap":"42Mi"}}]}` +
					`]}`))

			}
			return
		}
		// Pod Metrics from configured namespace
		if req.URL.Path == "/apis/metrics.k8s.io/v1beta1/namespaces/default/pods" {
			_, _ = w.Write([]byte(`{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[` +
				`{"metadata":{"name":"pod-1","namespace":"default"},"containers":[{"name":"container-1","usage":{"cpu":"10m","memory":"20Mi","swap":"13Mi"}},{"name":"container-2","usage":{"cpu":"30m","memory":"40Mi","swap":"37Mi"}}]}` +
				`]}`))
			return
		}
		// Pod Metrics from ns-5 namespace
		if req.URL.Path == "/apis/metrics.k8s.io/v1beta1/namespaces/ns-5/pods" {
			_, _ = w.Write([]byte(`{"kind":"PodMetricsList","apiVersion":"metrics.k8s.io/v1beta1","items":[` +
				`{"metadata":{"name":"pod-ns-5-1","namespace":"ns-5"},"containers":[{"name":"container-1","usage":{"cpu":"10m","memory":"20Mi","swap":"42Mi"}}]}` +
				`]}`))
			return
		}
		// Pod Metrics from ns-5 namespace with pod-ns-5-5 pod name
		if req.URL.Path == "/apis/metrics.k8s.io/v1beta1/namespaces/ns-5/pods/pod-ns-5-5" {
			_, _ = w.Write([]byte(`{"kind":"PodMetrics","apiVersion":"metrics.k8s.io/v1beta1",` +
				`"metadata":{"name":"pod-ns-5-5","namespace":"ns-5"},` +
				`"containers":[{"name":"container-1","usage":{"cpu":"13m","memory":"37Mi","swap":"42Mi"}}]` +
				`}`))
			return
		}
		// Pod Metrics from configured namespace with pod-1 pod name
		if req.URL.Path == "/apis/metrics.k8s.io/v1beta1/namespaces/default/pods/pod-1" {
			_, _ = w.Write([]byte(`{"kind":"PodMetrics","apiVersion":"metrics.k8s.io/v1beta1",` +
				`"metadata":{"name":"pod-1","namespace":"default"},` +
				`"containers":[{"name":"container-1","usage":{"cpu":"11m","memory":"22Mi","swap":"33Mi"}}]` +
				`}`))
		}
	}))
	s.InitMcpClient()

	s.Run("pods_top(defaults) returns pod metrics from all namespaces", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedHeaders := regexp.MustCompile(`(?m)^\s*NAMESPACE\s+POD\s+NAME\s+CPU\(cores\)\s+MEMORY\(bytes\)\s+SWAP\(bytes\)\s*$`)
		s.Regexpf(expectedHeaders, textContent, "expected headers '%s' not found in output:\n%s", expectedHeaders.String(), textContent)
		expectedRows := []string{
			"default\\s+pod-1\\s+container-1\\s+100m\\s+200Mi\\s+13Mi",
			"default\\s+pod-1\\s+container-2\\s+200m\\s+300Mi\\s+37Mi",
			"ns-1\\s+pod-2\\s+container-1-ns-1\\s+300m\\s+400Mi\\s+42Mi",
		}

		for _, row := range expectedRows {
			s.Regexpf(row, textContent, "expected row '%s' not found in output:\n%s", row, textContent)
		}

		expectedTotal := regexp.MustCompile(`(?m)^\s+600m\s+900Mi\s+92Mi\s*$`)
		s.Regexpf(expectedTotal, textContent, "expected total row '%s' not found in output:\n%s", expectedTotal.String(), textContent)
		s.Run("structured metrics aggregate all containers per pod", func() {
			encoded, err := json.Marshal(result.StructuredContent)
			s.Require().NoError(err)
			var payload struct {
				Items []map[string]any `json:"items"`
			}
			s.Require().NoError(json.Unmarshal(encoded, &payload))
			s.ElementsMatch([]map[string]any{
				{"Name": "pod-1", "Namespace": "default", "CPU": "300m", "Memory": "500Mi"},
				{"Name": "pod-2", "Namespace": "ns-1", "CPU": "300m", "Memory": "400Mi"},
			}, payload.Items)
		})
	})

	s.Run("pods_top(allNamespaces=false) returns pod metrics from configured namespace", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"all_namespaces": false,
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedRows := []string{
			"default\\s+pod-1\\s+container-1\\s+10m\\s+20Mi\\s+13Mi",
			"default\\s+pod-1\\s+container-2\\s+30m\\s+40Mi\\s+37Mi",
		}
		for _, row := range expectedRows {
			s.Regexpf(row, textContent, "expected row '%s' not found in output:\n%s", row, textContent)
		}

		expectedTotal := regexp.MustCompile(`(?m)^\s+40m\s+60Mi\s+50Mi\s*$`)
		s.Regexpf(expectedTotal, textContent, "expected total row '%s' not found in output:\n%s", expectedTotal.String(), textContent)
	})

	s.Run("pods_top(namespace=ns-5) returns pod metrics from provided namespace", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"namespace": "ns-5",
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedRow := regexp.MustCompile(`ns-5\s+pod-ns-5-1\s+container-1\s+10m\s+20Mi\s+42Mi`)
		s.Regexpf(expectedRow, textContent, "expected row '%s' not found in output:\n%s", expectedRow.String(), textContent)

		expectedTotal := regexp.MustCompile(`(?m)^\s+10m\s+20Mi\s+42Mi\s*$`)
		s.Regexpf(expectedTotal, textContent, "expected total row '%s' not found in output:\n%s", expectedTotal.String(), textContent)
	})

	s.Run("pods_top(namespace=ns-5,name=pod-ns-5-5) returns pod metrics from provided namespace and name", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"namespace": "ns-5",
			"name":      "pod-ns-5-5",
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedRow := regexp.MustCompile(`ns-5\s+pod-ns-5-5\s+container-1\s+13m\s+37Mi\s+42Mi`)
		s.Regexpf(expectedRow, textContent, "expected row '%s' not found in output:\n%s", expectedRow.String(), textContent)

		expectedTotal := regexp.MustCompile(`(?m)^\s+13m\s+37Mi\s+42Mi\s*$`)
		s.Regexpf(expectedTotal, textContent, "expected total row '%s' not found in output:\n%s", expectedTotal.String(), textContent)
	})

	s.Run("pods_top(name=pod-1) returns pod metrics for that name from all namespaces", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"name": "pod-1",
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedRows := []string{
			"default\\s+pod-1\\s+container-1\\s+12m\\s+24Mi\\s+36Mi",
			"ns-1\\s+pod-1\\s+container-1\\s+14m\\s+28Mi\\s+42Mi",
		}
		for _, row := range expectedRows {
			s.Regexpf(row, textContent, "expected row '%s' not found in output:\n%s", row, textContent)
		}
		s.NotContainsf(textContent, "pod-10", "unexpected pod pod-10 in output:\n%s", textContent)

		expectedTotal := regexp.MustCompile(`(?m)^\s+26m\s+52Mi\s+78Mi\s*$`)
		s.Regexpf(expectedTotal, textContent, "expected total row '%s' not found in output:\n%s", expectedTotal.String(), textContent)
	})

	s.Run("pods_top(all_namespaces=false,name=pod-1) returns pod metrics from configured namespace", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"all_namespaces": false,
			"name":           "pod-1",
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedRow := regexp.MustCompile(`default\s+pod-1\s+container-1\s+11m\s+22Mi\s+33Mi`)
		s.Regexpf(expectedRow, textContent, "expected row '%s' not found in output:\n%s", expectedRow.String(), textContent)
		s.NotContainsf(textContent, "ns-1", "unexpected namespace ns-1 in output:\n%s", textContent)
	})

	s.Run("pods_top(name=no-such-pod) returns not found", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"name": "no-such-pod",
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		s.Require().True(result.IsError, "call tool should have returned an error")
		s.Containsf(result.Content[0].(*mcp.TextContent).Text, `pods.metrics.k8s.io "no-such-pod" not found`,
			"call tool returned unexpected content: %s", result.Content[0].(*mcp.TextContent).Text)
	})

	s.Run("pods_top[label_selector=app=pod-ns-5-42] returns pod metrics from pods matching selector", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{
			"label_selector": "app=pod-ns-5-42",
		})
		s.Require().NotNil(result)
		s.NoErrorf(err, "call tool failed %v", err)
		textContent := result.Content[0].(*mcp.TextContent).Text
		s.Falsef(result.IsError, "call tool failed %v", textContent)

		expectedRow := regexp.MustCompile(`ns-5\s+pod-ns-5-42\s+container-1\s+42m\s+42Mi`)
		s.Regexpf(expectedRow, textContent, "expected row '%s' not found in output:\n%s", expectedRow.String(), textContent)

		expectedTotal := regexp.MustCompile(`(?m)^\s+42m\s+42Mi\s+42Mi\s*$`)
		s.Regexpf(expectedTotal, textContent, "expected total row '%s' not found in output:\n%s", expectedTotal.String(), textContent)
	})
}

func (s *PodsTopSuite) TestPodsTopDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [ { group = "metrics.k8s.io", version = "v1beta1" } ]
	`)
	s.discoveryHandler.AddAPIResourceList(metav1.APIResourceList{
		GroupVersion: "metrics.k8s.io/v1beta1",
		APIResources: []metav1.APIResource{
			{Name: "pods", Kind: "PodMetrics", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
		},
	})
	s.InitMcpClient()

	s.Run("pods_top (denied)", func() {
		result, err := s.CallTool("pods_top", map[string]interface{}{})
		s.Require().NotNil(result, "toolResult should not be nil")
		s.Run("has error", func() {
			s.Truef(result.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := result.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get pods top:(.+:)? resource not allowed: metrics.k8s.io/v1beta1, Kind=PodMetrics"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
}

func TestPodsTop(t *testing.T) {
	suite.Run(t, new(PodsTopSuite))
}
