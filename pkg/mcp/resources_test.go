package mcp

import (
	"context"
	"encoding/json"
	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config/configtest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/suite"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/api/rbac/v1"
	apiextensionsapiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/typed/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"
)

type ResourcesSuite struct {
	BaseMcpSuite
}

func (s *ResourcesSuite) TestResourcesList() {
	s.InitMcpClient()
	s.Run("resources_list with missing apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_list", map[string]interface{}{})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to list resources, missing argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_list with missing kind returns error", func() {
		toolResult, _ := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to list resources, missing argument kind", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_list with invalid apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "invalid/api/version", "kind": "Pod"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to list resources, invalid argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_list with nonexistent apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "custom.non.existent.example.com/v1", "kind": "Custom"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf(`failed to list resources: no matches for kind "Custom" in version "custom.non.existent.example.com/v1"`,
			toolResult.Content[0].(*mcp.TextContent).Text, "invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_list(apiVersion=v1, kind=Namespace) returns namespaces", func() {
		namespaces, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace"})
		s.Run("no error", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(namespaces.IsError, "call tool failed")
		})
		var decodedNamespaces []unstructured.Unstructured
		err = yaml.Unmarshal([]byte(namespaces.Content[0].(*mcp.TextContent).Text), &decodedNamespaces)
		s.Run("has yaml content", func() {
			s.Nilf(err, "invalid tool result content %v", err)
		})
		s.Run("returns more than 2 items", func() {
			s.Truef(len(decodedNamespaces) >= 3, "invalid namespace count, expected >2, got %v", len(decodedNamespaces))
		})
		s.Run("returns structured content with items", func() {
			s.Require().NotNil(namespaces.StructuredContent, "expected structuredContent for resources_list")
			structured, ok := namespaces.StructuredContent.(map[string]interface{})
			s.Require().True(ok, "expected structuredContent to be wrapped in an object per MCP spec")
			items, ok := structured["items"].([]interface{})
			s.Require().True(ok, "expected items array in structured content")
			s.Truef(len(items) >= 3, "expected >=3 structured items, got %d", len(items))
			first, ok := items[0].(map[string]interface{})
			s.Require().True(ok, "expected each item to be a map")
			s.Equal("Namespace", first["kind"], "structured item kind should be Namespace")
			s.Equal("v1", first["apiVersion"], "structured item apiVersion should be v1")
		})
	})
	s.Run("resources_list with label selector returns filtered pods", func() {
		s.Run("list pods with app=nginx label", func() {
			result, err := s.CallTool("resources_list", map[string]interface{}{
				"apiVersion":    "v1",
				"kind":          "Pod",
				"namespace":     "default",
				"labelSelector": "app=nginx",
			})
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed")

			var decodedPods []unstructured.Unstructured
			err = yaml.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &decodedPods)
			s.Nilf(err, "invalid tool result content %v", err)

			s.Lenf(decodedPods, 1, "expected 1 pod, got %d", len(decodedPods))
			s.Equalf("a-pod-in-default", decodedPods[0].GetName(), "expected a-pod-in-default, got %s", decodedPods[0].GetName())
		})
		s.Run("list pods with multiple label selectors", func() {
			result, err := s.CallTool("resources_list", map[string]interface{}{
				"apiVersion":    "v1",
				"kind":          "Pod",
				"namespace":     "default",
				"labelSelector": "test-label=test-value,another=value",
			})
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed")

			var decodedPods []unstructured.Unstructured
			err = yaml.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &decodedPods)
			s.Nilf(err, "invalid tool result content %v", err)

			s.Lenf(decodedPods, 0, "expected 0 pods, got %d", len(decodedPods))
		})
	})
	s.Run("resources_list with field selector returns filtered pods", func() {
		// Create an additional pod in default namespace to verify it gets excluded
		kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
		_, _ = kc.CoreV1().Pods("default").Create(s.T().Context(), &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "resources-field-excluded",
				Labels: map[string]string{"app": "nginx"},
			},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "nginx", Image: "nginx"}}},
		}, metav1.CreateOptions{})

		s.Run("list pods with metadata.name field selector returns only matching pod", func() {
			result, err := s.CallTool("resources_list", map[string]interface{}{
				"apiVersion":    "v1",
				"kind":          "Pod",
				"namespace":     "default",
				"fieldSelector": "metadata.name=a-pod-in-default",
			})
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed")

			var decodedPods []unstructured.Unstructured
			err = yaml.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &decodedPods)
			s.Nilf(err, "invalid tool result content %v", err)

			s.Lenf(decodedPods, 1, "expected exactly 1 pod, got %d", len(decodedPods))
			s.Equalf("a-pod-in-default", decodedPods[0].GetName(), "expected a-pod-in-default, got %s", decodedPods[0].GetName())
			for _, pod := range decodedPods {
				s.NotEqualf("resources-field-excluded", pod.GetName(), "resources-field-excluded should have been filtered out")
			}
		})
		s.Run("list pods with combined label and field selectors excludes pod with same label but different name", func() {
			result, err := s.CallTool("resources_list", map[string]interface{}{
				"apiVersion":    "v1",
				"kind":          "Pod",
				"namespace":     "default",
				"labelSelector": "app=nginx",
				"fieldSelector": "metadata.name=a-pod-in-default",
			})
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed")

			var decodedPods []unstructured.Unstructured
			err = yaml.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &decodedPods)
			s.Nilf(err, "invalid tool result content %v", err)

			s.Lenf(decodedPods, 1, "expected exactly 1 pod, got %d", len(decodedPods))
			s.Equalf("a-pod-in-default", decodedPods[0].GetName(), "expected a-pod-in-default, got %s", decodedPods[0].GetName())
			for _, pod := range decodedPods {
				s.NotEqualf("resources-field-excluded", pod.GetName(), "resources-field-excluded has same label but should be filtered by fieldSelector")
			}
		})
	})
}

func (s *ResourcesSuite) TestResourcesListDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [
			{ version = "v1", kind = "Secret" },
			{ group = "rbac.authorization.k8s.io", version = "v1" }
		]
	`)
	s.InitMcpClient()
	s.Run("resources_list (denied by kind)", func() {
		deniedByKind, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "Secret"})
		s.Run("has error", func() {
			s.Truef(deniedByKind.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByKind.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to list resources:(.+:)? resource not allowed: /v1, Kind=Secret"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_list (denied by group)", func() {
		deniedByGroup, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role"})
		s.Run("has error", func() {
			s.Truef(deniedByGroup.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByGroup.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to list resources:(.+:)? resource not allowed: rbac.authorization.k8s.io/v1, Kind=Role"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_list (not denied) returns list", func() {
		allowedResource, _ := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace"})
		s.Falsef(allowedResource.IsError, "call tool should not fail")
	})
}

func (s *ResourcesSuite) TestResourcesListForbiddenStructuredStatus() {
	s.InitMcpClient()
	defer restoreAuth(s.T().Context())
	revokeAllowAll(s.T())

	s.Run("resources_list (forbidden) returns Forbidden status", func() {
		result, _ := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap"})
		s.Require().True(result.IsError, "call tool should fail")
		structured, ok := result.StructuredContent.(map[string]interface{})
		s.Require().Truef(ok, "expected structured Status, got %T", result.StructuredContent)
		s.Equal("Forbidden", structured["reason"])
		s.EqualValues(json.Number("403"), structured["code"])
	})
}

func (s *ResourcesSuite) TestResourcesListForbidden() {
	s.InitMcpClient()
	defer restoreAuth(s.T().Context())
	revokeAllowAll(s.T())

	s.Run("resources_list (forbidden)", func() {
		capture := s.StartCapturingLogNotifications()
		toolResult, _ := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap"})
		s.Run("returns error", func() {
			s.Truef(toolResult.IsError, "call tool should fail")
			s.Contains(toolResult.Content[0].(*mcp.TextContent).Text, "forbidden",
				"error message should indicate forbidden")
		})
		s.Run("sends log notification", func() {
			logNotification := capture.RequireLogNotification(s.T(), 2*time.Second)
			s.Equal("error", logNotification.Level, "forbidden errors should log at error level")
			s.Contains(logNotification.Data, "Permission denied", "log message should indicate permission denied")
		})
	})
}

func (s *ResourcesSuite) TestResourcesListAsTable() {
	s.Cfg.ListOutput.SetForTest("table")
	s.Require().NoError(EnvTestInOpenShift(s.T().Context()), "Expected to configure test for OpenShift")
	s.T().Cleanup(func() {
		s.Require().NoError(EnvTestInOpenShiftClear(s.T().Context()), "Expected to clear OpenShift test configuration")
	})
	s.InitMcpClient()

	s.Run("resources_list(apiVersion=v1, kind=ConfigMap) (list_output=table)", func() {
		kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
		_, _ = kc.CoreV1().ConfigMaps("default").Create(s.T().Context(), &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "a-configmap-to-list-as-table", Labels: map[string]string{"resource": "config-map"}},
			Data:       map[string]string{"key": "value"},
		}, metav1.CreateOptions{})
		configMapList, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap"})
		s.Run("no error", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(configMapList.IsError, "call tool failed")
		})
		s.Require().NotNil(configMapList, "Expected tool result from call")
		outConfigMapList := configMapList.Content[0].(*mcp.TextContent).Text
		s.Run("returns column headers for ConfigMap list", func() {
			expectedHeaders := "NAMESPACE\\s+APIVERSION\\s+KIND\\s+NAME\\s+DATA\\s+AGE\\s+LABELS"
			m, e := regexp.MatchString(expectedHeaders, outConfigMapList)
			s.Truef(m, "Expected headers '%s' not found in output:\n%s", expectedHeaders, outConfigMapList)
			s.NoErrorf(e, "Error matching headers regex: %v", e)
		})
		s.Run("returns formatted row for a-configmap-to-list-as-table", func() {
			expectedRow := "(?<namespace>default)\\s+" +
				"(?<apiVersion>v1)\\s+" +
				"(?<kind>ConfigMap)\\s+" +
				"(?<name>a-configmap-to-list-as-table)\\s+" +
				"(?<data>1)\\s+" +
				"(?<age>(\\d+m)?(\\d+s)?)\\s+" +
				"(?<labels>resource=config-map)"
			m, e := regexp.MatchString(expectedRow, outConfigMapList)
			s.Truef(m, "Expected row '%s' not found in output:\n%s", expectedRow, outConfigMapList)
			s.NoErrorf(e, "Error matching row regex: %v", e)
		})
		s.Run("returns structured content from table", func() {
			s.Require().NotNil(configMapList.StructuredContent, "expected structuredContent for table output")
			structured, ok := configMapList.StructuredContent.(map[string]interface{})
			s.Require().True(ok, "expected structuredContent to be wrapped in an object per MCP spec")
			items, ok := structured["items"].([]interface{})
			s.Require().True(ok, "expected items array in structured content")
			s.Truef(len(items) >= 1, "expected >=1 structured items, got %d", len(items))
			var found bool
			for _, item := range items {
				row, ok := item.(map[string]interface{})
				if !ok {
					continue
				}
				if name, _ := row["Name"].(string); name == "a-configmap-to-list-as-table" {
					found = true
					break
				}
			}
			s.True(found, "expected to find a-configmap-to-list-as-table in structured content items")
		})
	})

	s.Run("resources_list(apiVersion=route.openshift.io/v1, kind=Route) (list_output=table)", func() {
		_, _ = dynamic.NewForConfigOrDie(test.EnvTestRestConfig()).
			Resource(schema.GroupVersionResource{Group: "route.openshift.io", Version: "v1", Resource: "routes"}).
			Namespace("default").
			Create(s.T().Context(), &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "route.openshift.io/v1",
				"kind":       "Route",
				"metadata": map[string]interface{}{
					"name": "an-openshift-route-to-list-as-table",
				},
			}}, metav1.CreateOptions{})
		routeList, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "route.openshift.io/v1", "kind": "Route"})
		s.Run("no error", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(routeList.IsError, "call tool failed")
		})
		s.Require().NotNil(routeList, "Expected tool result from call")
		outRouteList := routeList.Content[0].(*mcp.TextContent).Text
		s.Run("returns column headers for Route list", func() {
			expectedHeaders := "NAMESPACE\\s+APIVERSION\\s+KIND\\s+NAME\\s+AGE\\s+LABELS"
			m, e := regexp.MatchString(expectedHeaders, outRouteList)
			s.Truef(m, "Expected headers '%s' not found in output:\n%s", expectedHeaders, outRouteList)
			s.NoErrorf(e, "Error matching headers regex: %v", e)
		})
		s.Run("returns formatted row for an-openshift-route-to-list-as-table", func() {
			expectedRow := "(?<namespace>default)\\s+" +
				"(?<apiVersion>route.openshift.io/v1)\\s+" +
				"(?<kind>Route)\\s+" +
				"(?<name>an-openshift-route-to-list-as-table)\\s+" +
				"(?<age>(\\d+m)?(\\d+s)?)\\s+" +
				"(?<labels><none>)"
			m, e := regexp.MatchString(expectedRow, outRouteList)
			s.Truef(m, "Expected row '%s' not found in output:\n%s", expectedRow, outRouteList)
			s.NoErrorf(e, "Error matching row regex: %v", e)
		})
	})
}

func (s *ResourcesSuite) TestResourcesGet() {
	s.InitMcpClient()
	s.Run("resources_get with missing apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_get", map[string]interface{}{})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get resource, missing argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_get with missing kind returns error", func() {
		toolResult, _ := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get resource, missing argument kind", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_get with invalid apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "invalid/api/version", "kind": "Pod", "name": "a-pod"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get resource, invalid argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_get with nonexistent apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "custom.non.existent.example.com/v1", "kind": "Custom", "name": "a-custom"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf(`failed to get resource: no matches for kind "Custom" in version "custom.non.existent.example.com/v1"`,
			toolResult.Content[0].(*mcp.TextContent).Text, "invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_get with missing name returns error", func() {
		toolResult, _ := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get resource, missing argument name", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_get with nonexistent resource", func() {
		capture := s.StartCapturingLogNotifications()
		toolResult, _ := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "nonexistent-configmap"})
		s.Run("returns error", func() {
			s.Truef(toolResult.IsError, "call tool should fail")
			s.Equalf(`failed to get resource: configmaps "nonexistent-configmap" not found`,
				toolResult.Content[0].(*mcp.TextContent).Text, "invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
		})
		s.Run("sends log notification", func() {
			logNotification := capture.RequireLogNotification(s.T(), 2*time.Second)
			s.Equal("info", logNotification.Level, "not found errors should log at info level")
			s.Contains(logNotification.Data, "Resource not found", "log message should indicate resource not found")
		})
	})
	s.Run("resources_get returns namespace", func() {
		namespace, err := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace", "name": "default"})
		s.Run("no error", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(namespace.IsError, "call tool failed")
		})
		var decodedNamespace unstructured.Unstructured
		err = yaml.Unmarshal([]byte(namespace.Content[0].(*mcp.TextContent).Text), &decodedNamespace)
		s.Run("has yaml content", func() {
			s.Nilf(err, "invalid tool result content %v", err)
		})
		s.Run("returns default namespace", func() {
			s.Equalf("default", decodedNamespace.GetName(), "invalid namespace name, expected default, got %v", decodedNamespace.GetName())
		})
		s.Run("returns structured content", func() {
			s.Require().NotNil(namespace.StructuredContent, "expected structuredContent for resources_get")
			structured, ok := namespace.StructuredContent.(map[string]interface{})
			s.Require().True(ok, "expected structuredContent to be a map")
			s.Equal("Namespace", structured["kind"], "structured kind should be Namespace")
			s.Equal("v1", structured["apiVersion"], "structured apiVersion should be v1")
			metadata, ok := structured["metadata"].(map[string]interface{})
			s.Require().True(ok, "expected metadata map in structured content")
			s.Equal("default", metadata["name"], "structured metadata.name should be default")
		})
	})
}

func (s *ResourcesSuite) TestResourcesStructuredStatusErrors() {
	s.InitMcpClient()
	status := func(result *mcp.CallToolResult) map[string]interface{} {
		s.Require().True(result.IsError, "call tool should fail")
		s.NotEmpty(result.Content, "text content is retained")
		structured, ok := result.StructuredContent.(map[string]interface{})
		s.Require().Truef(ok, "expected structured Status, got %T", result.StructuredContent)
		return structured
	}
	s.Run("resources_get on missing resource returns NotFound status", func() {
		result, _ := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "namespace": "default", "name": "missing"})
		st := status(result)
		s.Equal("NotFound", st["reason"])
		s.EqualValues(json.Number("404"), st["code"])
	})
	s.Run("resources_delete on missing resource returns NotFound status", func() {
		result, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "namespace": "default", "name": "missing"})
		s.Equal("NotFound", status(result)["reason"])
	})
	s.Run("resources_create_or_update with invalid resource returns Invalid status with causes", func() {
		result, _ := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": "apiVersion: v1\nkind: Service\nmetadata:\n  name: invalid-svc\n  namespace: default\nspec:\n  type: NotAType\n"})
		st := status(result)
		s.Equal("Invalid", st["reason"])
		s.EqualValues(json.Number("422"), st["code"])
	})
	s.Run("resources_create_or_update with stale resourceVersion returns Conflict status", func() {
		kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
		_, err := kc.CoreV1().ConfigMaps("default").Create(s.T().Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "conflict-cm"}}, metav1.CreateOptions{})
		s.Require().NoError(err)
		result, _ := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: conflict-cm\n  namespace: default\n  resourceVersion: \"1\"\ndata:\n  a: b\n"})
		st := status(result)
		s.Equal("Conflict", st["reason"])
		s.EqualValues(json.Number("409"), st["code"])
	})
}

func (s *ResourcesSuite) TestResourcesGetDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [
			{ version = "v1", kind = "Secret" },
			{ group = "rbac.authorization.k8s.io", version = "v1" }
		]
	`)
	s.InitMcpClient()
	kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	_, _ = kc.CoreV1().Secrets("default").Create(s.T().Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "denied-secret"},
	}, metav1.CreateOptions{})
	_, _ = kc.RbacV1().Roles("default").Create(s.T().Context(), &v1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "denied-role"},
	}, metav1.CreateOptions{})
	s.Run("resources_get (denied by kind)", func() {
		deniedByKind, err := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "Secret", "namespace": "default", "name": "denied-secret"})
		s.Run("has error", func() {
			s.Truef(deniedByKind.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByKind.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get resource:(.+:)? resource not allowed: /v1, Kind=Secret"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_get (denied by group)", func() {
		deniedByGroup, err := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "namespace": "default", "name": "denied-role"})
		s.Run("has error", func() {
			s.Truef(deniedByGroup.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByGroup.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get resource:(.+:)? resource not allowed: rbac.authorization.k8s.io/v1, Kind=Role"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_get (not denied) returns resource", func() {
		allowedResource, err := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace", "name": "default"})
		s.Falsef(allowedResource.IsError, "call tool should not fail")
		s.Nilf(err, "call tool should not return error object")
	})
}

func (s *ResourcesSuite) TestResourcesCreateOrUpdate() {
	s.InitMcpClient()
	client := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())

	s.Run("resources_create_or_update with nil resource returns error", func() {
		toolResult, _ := s.CallTool("resources_create_or_update", map[string]interface{}{})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to create or update resources, missing argument resource", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_create_or_update with empty resource returns error", func() {
		toolResult, _ := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": ""})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to create or update resources, missing argument resource", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})

	s.Run("resources_create_or_update with valid namespaced yaml resource", func() {
		configMapYaml := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a-cm-created-or-updated\n  namespace: default\n"
		resourcesCreateOrUpdateCm1, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": configMapYaml})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesCreateOrUpdateCm1.IsError, "call tool failed")
		})
		var decodedCreateOrUpdateCm1 []unstructured.Unstructured
		err = yaml.Unmarshal([]byte(resourcesCreateOrUpdateCm1.Content[0].(*mcp.TextContent).Text), &decodedCreateOrUpdateCm1)
		s.Run("returns yaml content", func() {
			s.Nilf(err, "invalid tool result content %v", err)
			s.Truef(strings.HasPrefix(resourcesCreateOrUpdateCm1.Content[0].(*mcp.TextContent).Text, "# The following resources (YAML) have been created or updated successfully"),
				"Expected success message, got %v", resourcesCreateOrUpdateCm1.Content[0].(*mcp.TextContent).Text)
			s.Lenf(decodedCreateOrUpdateCm1, 1, "invalid resource count, expected 1, got %v", len(decodedCreateOrUpdateCm1))
			s.Equalf("a-cm-created-or-updated", decodedCreateOrUpdateCm1[0].GetName(),
				"invalid resource name, expected a-cm-created-or-updated, got %v", decodedCreateOrUpdateCm1[0].GetName())
			s.NotEmptyf(decodedCreateOrUpdateCm1[0].GetUID(), "invalid uid, got %v", decodedCreateOrUpdateCm1[0].GetUID())
		})
		s.Run("creates ConfigMap", func() {
			cm, _ := client.CoreV1().ConfigMaps("default").Get(s.T().Context(), "a-cm-created-or-updated", metav1.GetOptions{})
			s.NotNil(cm, "ConfigMap not found")
		})
	})

	s.Run("resources_create_or_update with valid namespaced json resource", func() {
		configMapJson := "{\"apiVersion\": \"v1\", \"kind\": \"ConfigMap\", \"metadata\": {\"name\": \"a-cm-created-or-updated-2\", \"namespace\": \"default\"}}"
		resourcesCreateOrUpdateCm2, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": configMapJson})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesCreateOrUpdateCm2.IsError, "call tool failed")
		})
		s.Run("creates config map", func() {
			cm, _ := client.CoreV1().ConfigMaps("default").Get(s.T().Context(), "a-cm-created-or-updated-2", metav1.GetOptions{})
			s.NotNil(cm, "ConfigMap not found")
		})
	})

	s.Run("resources_create_or_update with valid cluster-scoped json resource", func() {
		customResourceDefinitionJson := `
          {
            "apiVersion": "apiextensions.k8s.io/v1",
            "kind": "CustomResourceDefinition",
            "metadata": {"name": "customs.example.com"},
            "spec": {
              "group": "example.com",
              "versions": [{
                "name": "v1","served": true,"storage": true,
                "schema": {"openAPIV3Schema": {"type": "object"}}
              }],
              "scope": "Namespaced",
              "names": {"plural": "customs","singular": "custom","kind": "Custom"}
            }
          }`
		resourcesCreateOrUpdateCrd, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": customResourceDefinitionJson})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesCreateOrUpdateCrd.IsError, "call tool failed")
		})
		s.Run("creates custom resource definition", func() {
			apiExtensionsV1Client := apiextensionsv1.NewForConfigOrDie(test.EnvTestRestConfig())
			_, err = apiExtensionsV1Client.CustomResourceDefinitions().Get(s.T().Context(), "customs.example.com", metav1.GetOptions{})
			s.Nilf(err, "custom resource definition not found")
		})
		s.Require().NoError(EnvTestWaitForAPIResourceCondition(s.T().Context(), "example.com", "v1", "customs", true))
	})

	s.Run("resources_create_or_update creates custom resource", func() {
		customJson := "{\"apiVersion\": \"example.com/v1\", \"kind\": \"Custom\", \"metadata\": {\"name\": \"a-custom-resource\"}}"
		resourcesCreateOrUpdateCustom, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": customJson})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesCreateOrUpdateCustom.IsError, "call tool failed, got: %v", resourcesCreateOrUpdateCustom.Content)
		})
		s.Run("creates custom resource", func() {
			dynamicClient := dynamic.NewForConfigOrDie(test.EnvTestRestConfig())
			_, err = dynamicClient.
				Resource(schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "customs"}).
				Namespace("default").
				Get(s.T().Context(), "a-custom-resource", metav1.GetOptions{})
			s.Nilf(err, "custom resource not found")
		})
	})

	s.Run("resources_create_or_update with valid namespaced json resource", func() {
		customJsonUpdated := "{\"apiVersion\": \"example.com/v1\", \"kind\": \"Custom\", \"metadata\": {\"name\": \"a-custom-resource\",\"annotations\": {\"updated\": \"true\"}}}"
		resourcesCreateOrUpdateCustomUpdated, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": customJsonUpdated})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesCreateOrUpdateCustomUpdated.IsError, "call tool failed")
		})
		s.Run("updates custom resource", func() {
			dynamicClient := dynamic.NewForConfigOrDie(test.EnvTestRestConfig())
			customResource, _ := dynamicClient.
				Resource(schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "customs"}).
				Namespace("default").
				Get(s.T().Context(), "a-custom-resource", metav1.GetOptions{})
			s.NotNil(customResource, "custom resource not found")
			annotations := customResource.GetAnnotations()
			s.Require().NotNil(annotations, "annotations should not be nil")
			s.Equalf("true", annotations["updated"], "custom resource not updated")
		})
	})

	s.Run("resources_create_or_update respects namespace from resource metadata", func() {
		configMapYaml := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a-cm-ns-from-metadata\n  namespace: ns-1\ndata:\n  key: value\n"
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": configMapYaml,
		})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool should not fail, got: %v", result.Content)
		})
		s.Run("creates ConfigMap in the namespace specified in the resource metadata", func() {
			cm, cmErr := client.CoreV1().ConfigMaps("ns-1").Get(s.T().Context(), "a-cm-ns-from-metadata", metav1.GetOptions{})
			s.Require().Nilf(cmErr, "ConfigMap not found in ns-1 namespace")
			s.Equalf("ns-1", cm.Namespace, "ConfigMap should be in the namespace from the resource metadata")
		})
		s.Run("does not create ConfigMap in the default namespace", func() {
			_, cmErr := client.CoreV1().ConfigMaps("default").Get(s.T().Context(), "a-cm-ns-from-metadata", metav1.GetOptions{})
			s.Errorf(cmErr, "ConfigMap should not exist in the default namespace")
		})
	})

	s.Run("resources_create_or_update strips status from resource", func() {
		configMapWithStatusYaml := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a-cm-with-status\n  namespace: default\ndata:\n  key: value\nstatus:\n  conditions:\n  - type: Ready\n    status: \"True\"\n"
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": configMapWithStatusYaml})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed")
		})
		s.Run("created resource does not contain status", func() {
			var decodedResources []unstructured.Unstructured
			err = yaml.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &decodedResources)
			s.Nilf(err, "invalid tool result content %v", err)
			s.Require().Lenf(decodedResources, 1, "expected 1 resource, got %d", len(decodedResources))
			_, hasStatus := decodedResources[0].Object["status"]
			s.Falsef(hasStatus, "status should have been stripped from the resource")
		})
		s.Run("persisted resource does not contain status", func() {
			cm, cmErr := client.CoreV1().ConfigMaps("default").Get(s.T().Context(), "a-cm-with-status", metav1.GetOptions{})
			s.Require().Nilf(cmErr, "ConfigMap not found")
			s.NotNil(cm, "ConfigMap not found")
			// Retrieve the resource via dynamic client to inspect the raw object for status
			dynamicClient := dynamic.NewForConfigOrDie(test.EnvTestRestConfig())
			raw, rawErr := dynamicClient.
				Resource(schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}).
				Namespace("default").
				Get(s.T().Context(), "a-cm-with-status", metav1.GetOptions{})
			s.Require().Nilf(rawErr, "failed to get raw resource")
			_, hasStatus := raw.Object["status"]
			s.Falsef(hasStatus, "status should not be present on the persisted resource")
		})
	})
}

// TestResourcesGetSelfHealsStaleRESTMapperForExternallyCreatedCRD proves
// resources_get succeeds for a CRD kind that was installed directly against
// the cluster (kubectl, an operator, Helm -- anything other than this
// server's own resources_create_or_update tool) after the RESTMapper had
// already cached its group/resource snapshot. resourceFor's only existing
// cache-invalidation path is resourcesCreateOrUpdate noticing a
// CustomResourceDefinition apply through *this* tool; a CRD installed any
// other way left resources_get/list/delete/scale permanently unable to find
// it without a server restart, which api_resources_list (its own fresh,
// uncached discovery.ServerPreferredResources() call) surfaced as a live
// discrepancy: discovery reports the kind, but every "regular" resource tool
// still can't resolve it.
func (s *ResourcesSuite) TestResourcesGetSelfHealsStaleRESTMapperForExternallyCreatedCRD() {
	s.InitMcpClient()

	// Force the RESTMapper to build and cache its full group/resource
	// snapshot now, before the CRD below exists -- DeferredDiscoveryRESTMapper
	// fetches everything in one shot on first use, not per-GVK, so any
	// resourceFor call is enough to reproduce the staleness.
	warmupResult, err := s.CallTool("resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace", "name": "default"})
	s.Require().NoError(err)
	s.Require().False(warmupResult.IsError, "warm-up call should succeed: %v", warmupResult.Content)

	apiExtensionsV1Client := apiextensionsv1.NewForConfigOrDie(test.EnvTestRestConfig())
	crd := &apiextensionsapiv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "freshwidgets.freshgroup.example.com"},
		Spec: apiextensionsapiv1.CustomResourceDefinitionSpec{
			Group: "freshgroup.example.com",
			Names: apiextensionsapiv1.CustomResourceDefinitionNames{Plural: "freshwidgets", Singular: "freshwidget", Kind: "FreshWidget"},
			Scope: apiextensionsapiv1.NamespaceScoped,
			Versions: []apiextensionsapiv1.CustomResourceDefinitionVersion{{
				Name: "v1", Served: true, Storage: true,
				Schema: &apiextensionsapiv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsapiv1.JSONSchemaProps{
					Type:                   "object",
					XPreserveUnknownFields: ptr.To(true),
				}},
			}},
		},
	}
	_, err = apiExtensionsV1Client.CustomResourceDefinitions().Create(s.T().Context(), crd, metav1.CreateOptions{})
	s.Require().NoError(err, "failed to create freshwidgets CRD directly against the cluster (bypassing resources_create_or_update)")
	s.T().Cleanup(func() {
		_ = apiExtensionsV1Client.CustomResourceDefinitions().Delete(context.Background(), crd.Name, metav1.DeleteOptions{})
	})
	s.Require().NoError(EnvTestWaitForAPIResourceCondition(s.T().Context(), "freshgroup.example.com", "v1", "freshwidgets", true))

	apiResourcesResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "FreshWidget"})
	s.Require().NoError(err)
	s.Require().False(apiResourcesResult.IsError,
		"api_resources_list must see a CRD installed directly against the cluster after cached discovery was warmed -- got: %v",
		apiResourcesResult.Content)
	var discoveredResources apiResourcesListToolResult
	s.Require().NoError(json.Unmarshal([]byte(apiResourcesResult.Content[0].(*mcp.TextContent).Text), &discoveredResources))
	discoveredFreshWidget := findAPIResourceByKind(discoveredResources.Resources, "FreshWidget")
	s.Require().NotNil(discoveredFreshWidget, "api_resources_list should return the externally created FreshWidget CRD")
	s.Equal("freshgroup.example.com/v1", discoveredFreshWidget.APIVersion)
	s.Equal("freshwidgets", discoveredFreshWidget.Name)

	dynamicClient := dynamic.NewForConfigOrDie(test.EnvTestRestConfig())
	_, err = dynamicClient.Resource(schema.GroupVersionResource{Group: "freshgroup.example.com", Version: "v1", Resource: "freshwidgets"}).
		Namespace("default").
		Create(s.T().Context(), &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "freshgroup.example.com/v1",
			"kind":       "FreshWidget",
			"metadata":   map[string]interface{}{"name": "fresh-instance"},
		}}, metav1.CreateOptions{})
	s.Require().NoError(err, "failed to create the FreshWidget instance directly against the cluster")

	toolResult, err := s.CallTool("resources_get", map[string]interface{}{
		"apiVersion": "freshgroup.example.com/v1",
		"kind":       "FreshWidget",
		"namespace":  "default",
		"name":       "fresh-instance",
	})
	s.Require().NoError(err)
	s.Falsef(toolResult.IsError,
		"resources_get must succeed for a CRD installed directly against the cluster after the RESTMapper's cache was already warmed -- "+
			"got: %v", toolResult.Content)
}

func (s *ResourcesSuite) TestResourcesCreateOrUpdateForcesSSA() {
	s.InitMcpClient()
	dynamicClient := dynamic.NewForConfigOrDie(test.EnvTestRestConfig())
	cmResource := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}

	s.Run("succeeds when another field manager owns the fields", func() {
		// Create a ConfigMap using SSA with a different field manager that owns the data fields
		cm := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata": map[string]interface{}{
					"name":      "cm-force-ssa-test",
					"namespace": "default",
				},
				"data": map[string]interface{}{
					"key": "original-value",
				},
			},
		}
		_, err := dynamicClient.Resource(cmResource).Namespace("default").Apply(
			s.T().Context(), "cm-force-ssa-test", cm, metav1.ApplyOptions{FieldManager: "other-manager"},
		)
		s.Require().NoError(err, "failed to create ConfigMap with other-manager")

		// Use resources_create_or_update to update the same field owned by "other-manager"
		// Without Force: true, this would fail with a conflict error
		updatedCmYaml := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm-force-ssa-test\n  namespace: default\ndata:\n  key: updated-value\n"
		toolResult, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": updatedCmYaml})
		s.Nilf(err, "call tool failed %v", err)
		s.Falsef(toolResult.IsError, "call tool should not fail, got: %v", toolResult.Content)

		// Verify the field was actually updated
		result, err := dynamicClient.Resource(cmResource).Namespace("default").Get(
			s.T().Context(), "cm-force-ssa-test", metav1.GetOptions{},
		)
		s.Require().NoError(err, "failed to get ConfigMap")
		data, _, _ := unstructured.NestedString(result.Object, "data", "key")
		s.Equal("updated-value", data, "ConfigMap data should be updated despite different field manager ownership")
	})
}

func (s *ResourcesSuite) TestResourcesCreateOrUpdateDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [
			{ version = "v1", kind = "Secret" },
			{ group = "rbac.authorization.k8s.io", version = "v1" }
		]
	`)
	s.InitMcpClient()
	s.Run("resources_create_or_update (denied by kind)", func() {
		secretYaml := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: a-denied-secret\n  namespace: default\n"
		deniedByKind, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": secretYaml})
		s.Run("has error", func() {
			s.Truef(deniedByKind.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByKind.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to create or update resources:(.+:)? resource not allowed: /v1, Kind=Secret"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_create_or_update (denied by group)", func() {
		roleYaml := "apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: a-denied-role\n  namespace: default\n"
		deniedByGroup, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": roleYaml})
		s.Run("has error", func() {
			s.Truef(deniedByGroup.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByGroup.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to create or update resources:(.+:)? resource not allowed: rbac.authorization.k8s.io/v1, Kind=Role"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_create_or_update (not denied) creates or updates resource", func() {
		configMapYaml := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a-cm-created-or-updated\n  namespace: default\n"
		allowedResource, err := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": configMapYaml})
		s.Falsef(allowedResource.IsError, "call tool should not fail")
		s.Nilf(err, "call tool should not return error object")
	})
}

func (s *ResourcesSuite) TestResourcesCreateOrUpdateForbidden() {
	s.InitMcpClient()
	defer restoreAuth(s.T().Context())
	revokeAllowAll(s.T())

	s.Run("resources_create_or_update (forbidden)", func() {
		capture := s.StartCapturingLogNotifications()
		configMapYaml := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a-forbidden-configmap\n  namespace: default\n"
		toolResult, _ := s.CallTool("resources_create_or_update", map[string]interface{}{"resource": configMapYaml})
		s.Run("returns error", func() {
			s.Truef(toolResult.IsError, "call tool should fail")
			s.Contains(toolResult.Content[0].(*mcp.TextContent).Text, "forbidden",
				"error message should indicate forbidden")
		})
		s.Run("sends log notification", func() {
			logNotification := capture.RequireLogNotification(s.T(), 2*time.Second)
			s.Equal("error", logNotification.Level, "forbidden errors should log at error level")
			s.Contains(logNotification.Data, "Permission denied", "log message should indicate permission denied")
		})
	})
}

func (s *ResourcesSuite) TestResourcesDelete() {
	s.InitMcpClient()
	client := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())

	s.Run("resources_delete with missing apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to delete resource, missing argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_delete with missing kind returns error", func() {
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to delete resource, missing argument kind", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_delete with invalid apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "invalid/api/version", "kind": "Pod", "name": "a-pod"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to delete resource, invalid argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_delete with nonexistent apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "custom.non.existent.example.com/v1", "kind": "Custom", "name": "a-custom"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf(`failed to delete resource: no matches for kind "Custom" in version "custom.non.existent.example.com/v1"`,
			toolResult.Content[0].(*mcp.TextContent).Text, "invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_delete with missing name returns error", func() {
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to delete resource, missing argument name", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_delete with nonexistent resource", func() {
		capture := s.StartCapturingLogNotifications()
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "nonexistent-configmap"})
		s.Run("returns error", func() {
			s.Truef(toolResult.IsError, "call tool should fail")
			s.Equalf(`failed to delete resource: configmaps "nonexistent-configmap" not found`,
				toolResult.Content[0].(*mcp.TextContent).Text, "invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
		})
		s.Run("sends log notification", func() {
			logNotification := capture.RequireLogNotification(s.T(), 2*time.Second)
			s.Equal("info", logNotification.Level, "not found errors should log at info level")
			s.Contains(logNotification.Data, "Resource not found", "log message should indicate resource not found")
		})
	})
	s.Run("resources_delete with invalid gracePeriodSeconds returns error", func() {
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "a-configmap", "gracePeriodSeconds": "-5"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to delete resource, invalid argument gracePeriodSeconds", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})

	s.Run("resources_delete with valid namespaced resource", func() {
		resourcesDeleteCm, err := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "a-configmap-to-delete"})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesDeleteCm.IsError, "call tool failed")
			s.Equalf("Resource deleted successfully", resourcesDeleteCm.Content[0].(*mcp.TextContent).Text,
				"invalid tool result content got: %v", resourcesDeleteCm.Content[0].(*mcp.TextContent).Text)
		})
		s.Run("deletes ConfigMap", func() {
			_, err := client.CoreV1().ConfigMaps("default").Get(s.T().Context(), "a-configmap-to-delete", metav1.GetOptions{})
			s.Error(err, "ConfigMap not deleted")
		})
	})

	s.Run("resources_delete with valid cluster scoped resource", func() {
		resourcesDeleteNamespace, err := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "Namespace", "name": "ns-to-delete"})
		s.Run("returns success", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(resourcesDeleteNamespace.IsError, "call tool failed")
			s.Equalf("Resource deleted successfully", resourcesDeleteNamespace.Content[0].(*mcp.TextContent).Text,
				"invalid tool result content got: %v", resourcesDeleteNamespace.Content[0].(*mcp.TextContent).Text)
		})
		s.Run(" deletes Namespace", func() {
			ns, err := client.CoreV1().Namespaces().Get(s.T().Context(), "ns-to-delete", metav1.GetOptions{})
			s.Truef(err != nil || (ns != nil && ns.DeletionTimestamp != nil), "Namespace not deleted")
		})
	})

	s.Run("resources_delete with valid gracePeriodSeconds", func() {
		_, _ = client.CoreV1().ConfigMaps("default").Create(s.T().Context(), &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "a-configmap-with-grace-period"},
		}, metav1.CreateOptions{})
		toolResult, _ := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "a-configmap-with-grace-period", "gracePeriodSeconds": int64(5)})
		s.Falsef(toolResult.IsError, "call tool should not fail")
	})
}

func (s *ResourcesSuite) TestResourcesDeleteDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [
			{ version = "v1", kind = "Secret" },
			{ group = "rbac.authorization.k8s.io", version = "v1" }
		]
	`)
	s.InitMcpClient()
	kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	_, _ = kc.CoreV1().ConfigMaps("default").Create(s.T().Context(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "allowed-configmap-to-delete"},
	}, metav1.CreateOptions{})
	s.Run("resources_delete (denied by kind)", func() {
		deniedByKind, err := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "Secret", "namespace": "default", "name": "denied-secret"})
		s.Run("has error", func() {
			s.Truef(deniedByKind.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByKind.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to delete resource:(.+:)? resource not allowed: /v1, Kind=Secret"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_delete (denied by group)", func() {
		deniedByGroup, err := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "namespace": "default", "name": "denied-role"})
		s.Run("has error", func() {
			s.Truef(deniedByGroup.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByGroup.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to delete resource:(.+:)? resource not allowed: rbac.authorization.k8s.io/v1, Kind=Role"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_delete (not denied) deletes resource", func() {
		allowedResource, err := s.CallTool("resources_delete", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "name": "allowed-configmap-to-delete"})
		s.Falsef(allowedResource.IsError, "call tool should not fail")
		s.Nilf(err, "call tool should not return error object")
	})
}

func (s *ResourcesSuite) TestResourcesScale() {
	s.InitMcpClient()
	kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	deploymentName := "deployment-to-scale"
	_, _ = kc.AppsV1().Deployments("default").Create(s.T().Context(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: deploymentName},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(int32(2)),
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"app": deploymentName},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": deploymentName}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "nginx", Image: "nginx"}},
				},
			},
		},
	}, metav1.CreateOptions{})

	s.Run("resources_scale with missing apiVersion returns error", func() {
		toolResult, _ := s.CallTool("resources_scale", map[string]interface{}{})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get/update resource scale, missing argument apiVersion", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_scale with missing kind returns error", func() {
		toolResult, _ := s.CallTool("resources_scale", map[string]interface{}{"apiVersion": "apps/v1"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get/update resource scale, missing argument kind", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_scale with missing name returns error", func() {
		toolResult, _ := s.CallTool("resources_scale", map[string]interface{}{"apiVersion": "apps/v1", "kind": "Deployment"})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Equalf("failed to get/update resource scale, missing argument name", toolResult.Content[0].(*mcp.TextContent).Text,
			"invalid error message, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("resources_scale get returns current scale", func() {
		result, err := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"namespace":  "default",
			"name":       deploymentName,
		})
		s.Run("no error", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed: %v", result.Content)
		})
		s.Run("returns scale yaml", func() {
			content := result.Content[0].(*mcp.TextContent).Text
			s.Truef(strings.HasPrefix(content, "# Current resource scale (YAML) is below"),
				"Expected success message, got %v", content)
			var decodedScale unstructured.Unstructured
			err = yaml.Unmarshal([]byte(strings.TrimPrefix(content, "# Current resource scale (YAML) is below\n")), &decodedScale)
			s.Nilf(err, "invalid tool result content %v", err)
			replicas, found, _ := unstructured.NestedInt64(decodedScale.Object, "spec", "replicas")
			s.Truef(found, "replicas not found in scale object")
			s.Equalf(int64(2), replicas, "expected 2 replicas, got %d", replicas)
		})
	})
	s.Run("resources_scale update changes the scale", func() {
		result, err := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"namespace":  "default",
			"name":       deploymentName,
			"scale":      5,
		})
		s.Run("no error", func() {
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(result.IsError, "call tool failed: %v", result.Content)
		})
		s.Run("returns updated scale yaml", func() {
			content := result.Content[0].(*mcp.TextContent).Text
			var decodedScale unstructured.Unstructured
			err = yaml.Unmarshal([]byte(strings.TrimPrefix(content, "# Current resource scale (YAML) is below\n")), &decodedScale)
			s.Nilf(err, "invalid tool result content %v", err)
			replicas, found, _ := unstructured.NestedInt64(decodedScale.Object, "spec", "replicas")
			s.Truef(found, "replicas not found in scale object")
			s.Equalf(int64(5), replicas, "expected 5 replicas after update, got %d", replicas)
		})
		s.Run("deployment was actually scaled", func() {
			deployment, _ := kc.AppsV1().Deployments("default").Get(s.T().Context(), deploymentName, metav1.GetOptions{})
			s.Equalf(int32(5), *deployment.Spec.Replicas, "expected 5 replicas in deployment, got %d", *deployment.Spec.Replicas)
		})
	})
	s.Run("resources_scale with nonexistent resource", func() {
		capture := s.StartCapturingLogNotifications()
		toolResult, _ := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"namespace":  "default",
			"name":       "nonexistent-deployment",
		})
		s.Run("returns error", func() {
			s.Truef(toolResult.IsError, "call tool should fail")
			s.Containsf(toolResult.Content[0].(*mcp.TextContent).Text, "not found",
				"expected not found error, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
		})
		s.Run("sends log notification", func() {
			logNotification := capture.RequireLogNotification(s.T(), 2*time.Second)
			s.Equal("info", logNotification.Level, "not found errors should log at info level")
			s.Contains(logNotification.Data, "Resource not found", "log message should indicate resource not found")
		})
	})
	s.Run("resources_scale with resource that does not support scale subresource returns error", func() {
		configMapName := "configmap-without-scale"
		_, _ = kc.CoreV1().ConfigMaps("default").Create(s.T().Context(), &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: configMapName},
			Data:       map[string]string{"key": "value"},
		}, metav1.CreateOptions{})
		toolResult, _ := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"namespace":  "default",
			"name":       configMapName,
		})
		s.Truef(toolResult.IsError, "call tool should fail")
		s.Containsf(toolResult.Content[0].(*mcp.TextContent).Text, "the server could not find the requested resource",
			"expected scale subresource not found error, got %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
}

func (s *ResourcesSuite) TestResourcesScaleDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [
			{ group = "apps", version = "v1" },
			{ group = "", version = "v1", kind = "ReplicationController" }
		]
	`)
	s.InitMcpClient()
	s.Run("resources_scale get (denied by kind)", func() {
		deniedByKind, err := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ReplicationController",
			"namespace":  "default",
			"name":       "nonexistent-rc",
		})
		s.Run("has error", func() {
			s.Truef(deniedByKind.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByKind.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get/update resource scale:(.+:)? resource not allowed: /v1, Kind=ReplicationController"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_scale update (denied by kind)", func() {
		deniedByKind, err := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ReplicationController",
			"namespace":  "default",
			"name":       "nonexistent-rc",
			"scale":      1337,
		})
		s.Run("has error", func() {
			s.Truef(deniedByKind.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByKind.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get/update resource scale:(.+:)? resource not allowed: /v1, Kind=ReplicationController"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_scale get (denied by group)", func() {
		deniedByGroup, err := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "StatefulSet",
			"namespace":  "default",
			"name":       "nonexistent-statefulset",
		})
		s.Run("has error", func() {
			s.Truef(deniedByGroup.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByGroup.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get/update resource scale:(.+:)? resource not allowed: apps/v1, Kind=StatefulSet"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
	s.Run("resources_scale update (denied by group)", func() {
		deniedByGroup, err := s.CallTool("resources_scale", map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "StatefulSet",
			"namespace":  "default",
			"name":       "nonexistent-statefulset",
			"scale":      1337,
		})
		s.Run("has error", func() {
			s.Truef(deniedByGroup.IsError, "call tool should fail")
			s.Nilf(err, "call tool should not return error object")
		})
		s.Run("describes denial", func() {
			msg := deniedByGroup.Content[0].(*mcp.TextContent).Text
			s.Contains(msg, "resource not allowed:")
			expectedMessage := "failed to get/update resource scale:(.+:)? resource not allowed: apps/v1, Kind=StatefulSet"
			s.Regexpf(expectedMessage, msg,
				"expected descriptive error '%s', got %v", expectedMessage, msg)
		})
	})
}

func (s *ResourcesSuite) TestResourcesListPagination() {
	s.InitMcpClient()
	kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	ns, err := kc.CoreV1().Namespaces().Create(s.T().Context(), &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "page-"},
	}, metav1.CreateOptions{})
	s.Require().NoError(err)
	for _, name := range []string{"page-a", "page-b", "page-c"} {
		_, createErr := kc.CoreV1().ConfigMaps(ns.Name).Create(s.T().Context(), &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: name},
		}, metav1.CreateOptions{})
		s.Require().NoError(createErr)
	}

	s.Run("pages through every configmap", func() {
		seen := map[string]bool{}
		cont := ""
		for page := 0; page < 5; page++ {
			args := map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"namespace":  ns.Name,
				"limit":      1,
			}
			if cont != "" {
				args["continue"] = cont
			}
			result, callErr := s.CallTool("resources_list", args)
			s.Require().NoError(callErr)
			s.Require().False(result.IsError, "page %d: %v", page, result.Content)
			text := result.Content[0].(*mcp.TextContent).Text
			var decoded []unstructured.Unstructured
			s.Require().NoError(yaml.Unmarshal([]byte(text), &decoded))
			s.Require().Len(decoded, 1)
			s.False(seen[decoded[0].GetName()])
			seen[decoded[0].GetName()] = true

			structured, ok := result.StructuredContent.(map[string]interface{})
			s.Require().True(ok)
			items, ok := structured["items"].([]interface{})
			s.Require().True(ok)
			s.Len(items, 1)
			next, _ := structured["continue"].(string)
			if next == "" {
				s.NotContains(text, "# continue:")
				break
			}
			s.Contains(text, "# continue: "+next)
			cont = next
		}
		s.Equal(map[string]bool{"page-a": true, "page-b": true, "page-c": true}, seen)
	})

	s.Run("rejects a negative limit", func() {
		result, callErr := s.CallTool("resources_list", map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"namespace":  ns.Name,
			"limit":      -1,
		})
		s.Require().NoError(callErr)
		s.True(result.IsError)
		s.Contains(result.Content[0].(*mcp.TextContent).Text, "limit must be greater than or equal to 0")
	})
}

func (s *ResourcesSuite) TestResourcesListPaginationAsTable() {
	s.Cfg.ListOutput.SetForTest("table")
	s.InitMcpClient()
	kc := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	ns, err := kc.CoreV1().Namespaces().Create(s.T().Context(), &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "page-table-"},
	}, metav1.CreateOptions{})
	s.Require().NoError(err)
	for _, name := range []string{"page-a", "page-b"} {
		_, createErr := kc.CoreV1().ConfigMaps(ns.Name).Create(s.T().Context(), &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: name},
		}, metav1.CreateOptions{})
		s.Require().NoError(createErr)
	}

	first, err := s.CallTool("resources_list", map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"namespace":  ns.Name,
		"limit":      1,
	})
	s.Require().NoError(err)
	s.Require().False(first.IsError)
	text := first.Content[0].(*mcp.TextContent).Text
	structured, ok := first.StructuredContent.(map[string]interface{})
	s.Require().True(ok)
	items, ok := structured["items"].([]interface{})
	s.Require().True(ok)
	s.Len(items, 1)
	cont, _ := structured["continue"].(string)
	s.NotEmpty(cont)
	s.Contains(text, "# continue: "+cont)
	s.Regexp(`page-[ab]`, text)

	second, err := s.CallTool("resources_list", map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"namespace":  ns.Name,
		"limit":      1,
		"continue":   cont,
	})
	s.Require().NoError(err)
	s.Require().False(second.IsError)
	secondStructured, ok := second.StructuredContent.(map[string]interface{})
	s.Require().True(ok)
	secondItems, ok := secondStructured["items"].([]interface{})
	s.Require().True(ok)
	s.Len(secondItems, 1)
	s.NotEqual(items[0].(map[string]interface{})["Name"], secondItems[0].(map[string]interface{})["Name"])
}

// apiResourceEntry and apiResourcesListToolResult mirror the JSON shape of
// the api_resources_list tool's structured output. Defined locally (rather
// than importing pkg/toolsets/core, whose result type is unexported anyway)
// to keep this a black-box test of the tool's public wire contract, per
// docs/dev/testing.md's "test the public API only" rule.
type apiResourceEntry struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Namespaced bool   `json:"namespaced"`
}

type apiResourcesListToolResult struct {
	Resources []apiResourceEntry `json:"resources"`
	Warning   string             `json:"warning,omitempty"`
}

func (s *ResourcesSuite) TestAPIResourcesList() {
	s.InitMcpClient()
	s.Run("api_resources_list without a kind filter returns an error", func() {
		// kind is mandatory: an unfiltered call would dump every API resource
		// type on the cluster (core kinds plus every CRD from every installed
		// operator/service mesh) into the LLM's context, which is both a token
		// cost and a source of confusion when the model already knows which
		// kind it's after. Forcing a filter keeps this a targeted lookup.
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{})
		s.Nilf(err, "call tool failed %v", err)
		s.Truef(toolResult.IsError, "expected an error when kind is omitted, got: %v", toolResult.Content)
		s.Containsf(toolResult.Content[0].(*mcp.TextContent).Text, "kind",
			"error message should mention the missing kind parameter, got: %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("api_resources_list with an empty kind filter returns an error", func() {
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": ""})
		s.Nilf(err, "call tool failed %v", err)
		s.Truef(toolResult.IsError, "expected an error for an empty kind filter, got: %v", toolResult.Content)
		s.Containsf(toolResult.Content[0].(*mcp.TextContent).Text, "must not be empty",
			"error message should reject an empty kind filter, got: %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("api_resources_list with a whitespace-only kind filter returns an error", func() {
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "   "})
		s.Nilf(err, "call tool failed %v", err)
		s.Truef(toolResult.IsError, "expected an error for a whitespace-only kind filter, got: %v", toolResult.Content)
		s.Containsf(toolResult.Content[0].(*mcp.TextContent).Text, "must not be empty",
			"error message should reject a whitespace-only kind filter, got: %v", toolResult.Content[0].(*mcp.TextContent).Text)
	})
	s.Run("api_resources_list with a kind filter returns known core and builtin kinds", func() {
		s.Run("includes the core Pod resource with its apiVersion and namespaced flag", func() {
			toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "pod"})
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(toolResult.IsError, "call tool failed: %v", toolResult.Content)

			var decoded apiResourcesListToolResult
			s.Require().NoError(json.Unmarshal([]byte(toolResult.Content[0].(*mcp.TextContent).Text), &decoded))
			pod := findAPIResourceByKind(decoded.Resources, "Pod")
			s.Require().NotNil(pod, "expected a Pod entry in api_resources_list output")
			s.Equal("v1", pod.APIVersion, "Pod's apiVersion should be v1")
			s.Equal("pods", pod.Name, "Pod's plural resource name should be pods")
			s.True(pod.Namespaced, "Pod should be reported as namespaced")
		})
		s.Run("includes the apps/v1 Deployment resource", func() {
			toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "deployment"})
			s.Nilf(err, "call tool failed %v", err)
			s.Falsef(toolResult.IsError, "call tool failed: %v", toolResult.Content)

			var decoded apiResourcesListToolResult
			s.Require().NoError(json.Unmarshal([]byte(toolResult.Content[0].(*mcp.TextContent).Text), &decoded))
			deployment := findAPIResourceByKind(decoded.Resources, "Deployment")
			s.Require().NotNil(deployment, "expected a Deployment entry in api_resources_list output")
			s.Equal("apps/v1", deployment.APIVersion, "Deployment's apiVersion should be apps/v1")
		})
	})
	s.Run("api_resources_list with kind filter narrows the results", func() {
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "deployment"})
		s.Nilf(err, "call tool failed %v", err)
		s.Falsef(toolResult.IsError, "call tool failed: %v", toolResult.Content)

		var decoded apiResourcesListToolResult
		s.Require().NoError(json.Unmarshal([]byte(toolResult.Content[0].(*mcp.TextContent).Text), &decoded))
		s.Run("only the exact matching kind is returned", func() {
			for _, r := range decoded.Resources {
				s.Equalf("deployment", strings.ToLower(r.Kind),
					"expected only the exact kind 'Deployment', got %s", r.Kind)
			}
		})
		s.Run("still finds the known Deployment kind", func() {
			s.NotNilf(findAPIResourceByKind(decoded.Resources, "Deployment"), "expected filter to still match Deployment")
		})
	})
	s.Run("api_resources_list with a filter matching nothing returns an empty list, not an error", func() {
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "nonexistentkindxyz"})
		s.Nilf(err, "call tool failed %v", err)
		s.Falsef(toolResult.IsError, "call tool failed: %v", toolResult.Content)

		var decoded apiResourcesListToolResult
		s.Require().NoError(json.Unmarshal([]byte(toolResult.Content[0].(*mcp.TextContent).Text), &decoded))
		s.Empty(decoded.Resources, "expected no resources to match a nonexistent kind filter")
	})
}

func (s *ResourcesSuite) TestAPIResourcesListDenied() {
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		denied_resources = [
			{ version = "v1", kind = "Secret" },
			{ group = "rbac.authorization.k8s.io", version = "v1" }
		]
	`)
	s.InitMcpClient()

	s.Run("api_resources_list excludes a resource denied by kind", func() {
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "Secret"})
		s.Nilf(err, "call tool failed %v", err)
		s.Falsef(toolResult.IsError, "call tool should return an empty filtered result: %v", toolResult.Content)

		var decoded apiResourcesListToolResult
		s.Require().NoError(json.Unmarshal([]byte(toolResult.Content[0].(*mcp.TextContent).Text), &decoded))
		s.Empty(decoded.Resources, "a kind-denied resource must not be exposed by discovery")
	})
	s.Run("api_resources_list excludes resources denied by group and version", func() {
		toolResult, err := s.CallTool("api_resources_list", map[string]interface{}{"kind": "Role"})
		s.Nilf(err, "call tool failed %v", err)
		s.Falsef(toolResult.IsError, "call tool should return an empty filtered result: %v", toolResult.Content)

		var decoded apiResourcesListToolResult
		s.Require().NoError(json.Unmarshal([]byte(toolResult.Content[0].(*mcp.TextContent).Text), &decoded))
		s.Empty(decoded.Resources, "a group/version-denied resource must not be exposed by discovery")
	})
}

func findAPIResourceByKind(resources []apiResourceEntry, kind string) *apiResourceEntry {
	for _, r := range resources {
		if r.Kind == kind {
			return &r
		}
	}
	return nil
}

func TestResources(t *testing.T) {
	suite.Run(t, new(ResourcesSuite))
}

func (s *ResourcesSuite) TestResourcesCreateOrUpdateDocumentSeparators() {
	s.InitMcpClient()
	client := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	cm := func(name string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n  namespace: default\n"
	}
	exists := func(name string) bool {
		_, err := client.CoreV1().ConfigMaps("default").Get(s.T().Context(), name, metav1.GetOptions{})
		return err == nil
	}
	s.Run("separator followed by a space applies every document", func() {
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": cm("sep-space-1") + "--- \n" + cm("sep-space-2") + "---\n" + cm("sep-space-3"),
		})
		s.Require().NoError(err)
		s.Falsef(result.IsError, "call tool failed: %v", result.Content)
		s.True(exists("sep-space-2"), "second document must be applied")
		s.True(exists("sep-space-3"), "third document must be applied")
	})
	s.Run("separator followed by a comment applies every document", func() {
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": cm("sep-comment-1") + "--- # second\n" + cm("sep-comment-2"),
		})
		s.Require().NoError(err)
		s.Falsef(result.IsError, "call tool failed: %v", result.Content)
		s.True(exists("sep-comment-2"), "second document must be applied")
	})
	s.Run("trailing separator followed by a newline succeeds", func() {
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": cm("sep-trailing-1") + "---\n",
		})
		s.Require().NoError(err)
		s.Falsef(result.IsError, "call tool failed: %v", result.Content)
		s.True(exists("sep-trailing-1"))
	})
	s.Run("comment-only document is skipped", func() {
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": cm("sep-commentdoc-1") + "---\n# only a comment\n---\n" + cm("sep-commentdoc-2"),
		})
		s.Require().NoError(err)
		s.Falsef(result.IsError, "call tool failed: %v", result.Content)
		s.True(exists("sep-commentdoc-2"))
	})
	s.Run("explicit empty object fails before anything is written", func() {
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": cm("sep-emptyobj-1") + "---\n{}\n---\n" + cm("sep-emptyobj-2"),
		})
		s.Require().NoError(err)
		s.True(result.IsError, "a {} document must fail the call")
		s.Contains(result.Content[0].(*mcp.TextContent).Text, "document 2: apiVersion and kind are required")
		s.False(exists("sep-emptyobj-1"), "no document may be applied when one is an empty object")
		s.False(exists("sep-emptyobj-2"), "no document may be applied when one is an empty object")
	})
	s.Run("document without kind fails before anything is written", func() {
		result, err := s.CallTool("resources_create_or_update", map[string]interface{}{
			"resource": cm("sep-nokind-1") + "---\napiVersion: v1\nmetadata:\n  name: sep-nokind-2\n",
		})
		s.Require().NoError(err)
		s.True(result.IsError)
		s.Contains(result.Content[0].(*mcp.TextContent).Text, "document 2: apiVersion and kind are required")
		s.False(exists("sep-nokind-1"), "no document may be applied when one cannot be decoded")
	})
}
