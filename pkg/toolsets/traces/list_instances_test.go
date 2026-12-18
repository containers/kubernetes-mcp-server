package traces

import (
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/traces/discovery"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type DiscoverySuite struct{ suite.Suite }

func TestDiscovery(t *testing.T) { suite.Run(t, new(DiscoverySuite)) }

func (s *DiscoverySuite) TestDiscoveredServiceEndpoints() {
	client := newMockK8sClient(
		newTempoStack("tracing", "stack", nil),
		newTempoStack("tracing", "stack-mt", []string{"dev"}),
		newTempoMonolithic("tracing", "mono", nil),
		newTempoMonolithic("tracing", "mono-mt", []string{"dev"}),
	)
	instances, err := discovery.ListInstances(s.T().Context(), client, nil)
	s.Require().NoError(err)
	s.Require().Len(instances, 4)
	expected := map[string]string{
		"stack":    "http://tempo-stack-query-frontend.tracing.svc.cluster.local:3200",
		"stack-mt": "https://tempo-stack-mt-gateway.tracing.svc.cluster.local:8080/api/traces/v1",
		"mono":     "http://tempo-mono.tracing.svc.cluster.local:3200",
		"mono-mt":  "https://tempo-mono-mt-gateway.tracing.svc.cluster.local:8080/api/traces/v1",
	}
	policy := backend.Policy{AllowedNamespaces: []string{"tracing"}, AllowInsecure: true}
	for _, instance := range instances {
		s.Run(instance.Name, func() {
			target, err := policy.Resolve(s.T().Context(), instance.Reference())
			s.Require().NoError(err)
			s.Equal(expected[instance.Name], target.URL())
		})
	}
}

func TestListInstancesHandler_Success(t *testing.T) {
	fakeClient := newMockK8sClient(
		newTempoStack("ns1", "stack1", []string{"tenant-a", "tenant-b"}),
		newTempoStack("ns2", "stack2", []string{"tenant-c"}),
	)

	result, err := listInstancesHandler(newTestParams(t, &Config{UseRoute: false}, fakeClient, nil))
	require.NoError(t, err)
	require.NoError(t, result.Error)
	output := result.StructuredContent.(listInstancesOutput)
	require.Len(t, output.Instances, 2)

	inst := output.Instances[0]
	require.Equal(t, "ns1", inst.Namespace)
	require.Equal(t, "stack1", inst.Name)
	require.Equal(t, []string{"tenant-a", "tenant-b"}, inst.Tenants)
	require.Equal(t, "Ready", inst.Status)

	inst2 := output.Instances[1]
	require.Equal(t, "ns2", inst2.Namespace)
	require.Equal(t, "stack2", inst2.Name)
}

func TestListInstancesHandler_TempoMonolithic(t *testing.T) {
	fakeClient := newMockK8sClient(
		newTempoMonolithic("mono-ns", "mono1", []string{}),
	)

	result, err := listInstancesHandler(newTestParams(t, &Config{UseRoute: false}, fakeClient, nil))
	require.NoError(t, err)
	require.NoError(t, result.Error)
	output := result.StructuredContent.(listInstancesOutput)
	require.Len(t, output.Instances, 1)

	inst := output.Instances[0]
	require.Equal(t, "mono-ns", inst.Namespace)
	require.Equal(t, "mono1", inst.Name)
	require.False(t, inst.Multitenancy)
	require.Empty(t, inst.Tenants)
	require.Equal(t, "Ready", inst.Status)
}

func TestListInstancesHandler_TempoMonolithic_Multitenancy(t *testing.T) {
	fakeClient := newMockK8sClient(
		newTempoMonolithic("mono-ns", "mono-mt", []string{"dev", "prod"}),
	)

	result, err := listInstancesHandler(newTestParams(t, &Config{UseRoute: false}, fakeClient, nil))
	require.NoError(t, err)
	require.NoError(t, result.Error)
	output := result.StructuredContent.(listInstancesOutput)
	require.Len(t, output.Instances, 1)

	inst := output.Instances[0]
	require.Equal(t, "mono-mt", inst.Name)
	require.True(t, inst.Multitenancy)
	require.Equal(t, []string{"dev", "prod"}, inst.Tenants)
}

func TestListInstancesHandler_MixedInstances(t *testing.T) {
	fakeClient := newMockK8sClient(
		newTempoStack("tracing", "stack1", []string{}),
		newTempoMonolithic("tracing", "mono1", []string{}),
	)

	result, err := listInstancesHandler(newTestParams(t, &Config{UseRoute: false}, fakeClient, nil))
	require.NoError(t, err)
	require.NoError(t, result.Error)
	output := result.StructuredContent.(listInstancesOutput)
	require.Len(t, output.Instances, 2)

	// TempoStacks are listed first, then TempoMonolithics
	require.Equal(t, "stack1", output.Instances[0].Name)
	require.Equal(t, "mono1", output.Instances[1].Name)
}

func TestListInstancesHandler_RemainsClusterWideWithAllowlist(t *testing.T) {
	cfg := &Config{AllowedNamespaces: []string{"platform-traces"}}
	k8sClient := newMockK8sClient(
		newTempoStack("platform-traces", "stack", nil),
		newTempoMonolithic("platform-traces", "mono", nil),
		newTempoStack("tenant", "stack", nil),
		newTempoMonolithic("tenant", "mono", nil),
	)

	result, err := listInstancesHandler(newTestParams(t, cfg, k8sClient, nil))
	require.NoError(t, err)
	require.NoError(t, result.Error)
	instances := result.StructuredContent.(listInstancesOutput).Instances
	require.Len(t, instances, 4)
	require.Len(t, k8sClient.Actions(), 2)
	for _, action := range k8sClient.Actions() {
		require.Empty(t, action.GetNamespace())
	}
}
