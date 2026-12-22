package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/stretchr/testify/suite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type ProviderKubeconfigTestSuite struct {
	BaseProviderSuite
	mockServer *test.MockServer
	provider   Provider
}

func (s *ProviderKubeconfigTestSuite) SetupTest() {
	// Kubeconfig provider is used when the multi-cluster feature is enabled with the kubeconfig strategy.
	// For this test suite we back the kubeconfig context with a mock API server.
	s.mockServer = test.NewMockServer()
	// Default discovery simulates a vanilla (non-OpenShift) cluster.
	s.mockServer.Handle(test.NewDiscoveryClientHandler())
	provider, err := NewProvider(s.T().Context(), func() *config.Config {
		c := config.New()
		c.KubeConfig.SetForTest(s.mockServer.KubeconfigFile(s.T()))
		return c
	}())
	s.Require().NoError(err, "Expected no error creating provider with kubeconfig")
	s.provider = provider
}

func (s *ProviderKubeconfigTestSuite) TearDownTest() {
	if s.mockServer != nil {
		s.mockServer.Close()
	}
}

func (s *ProviderKubeconfigTestSuite) TestType() {
	s.IsType(&kubeConfigClusterProvider{}, s.provider)
}

func (s *ProviderKubeconfigTestSuite) TestWithOpenShiftCluster() {
	// Serve the OpenShift discovery document so the Project GVK is present.
	s.mockServer.ResetHandlers()
	s.mockServer.Handle(test.NewInOpenShiftHandler())
	s.Run("has OpenShift Project GVK", func() {
		hasProjects, err := hasDiscoveredProject(s.T().Context(), NewClusterInspector(s.provider, config.BaseDefault()))
		s.Require().NoError(err)
		s.True(hasProjects, "Expected provider to report OpenShift Project GVK available")
	})
}

func (s *ProviderKubeconfigTestSuite) TestWithNonOpenShiftGVK() {
	s.Run("does not have non-existent GVK", func() {
		// Default (non-OpenShift) discovery returns a 404 for the missing GroupVersion.
		_, err := NewClusterInspector(s.provider, config.BaseDefault()).Discovery().ServerResourcesForGroupVersion(s.T().Context(), "nonexistent.example.com/v1").Default()
		s.True(api.IsNotFound(err), "Expected provider to report no nonexistent group/version: %v", err)
	})
}

func (s *ProviderKubeconfigTestSuite) TestAggregateGVKInspectionAcrossContexts() {
	s.Run("returns true when one of several targets has the GVK", func() {
		openshift := test.NewMockServer()
		s.T().Cleanup(openshift.Close)
		openshift.Handle(test.NewInOpenShiftHandler())

		vanilla := test.NewMockServer()
		s.T().Cleanup(vanilla.Close)
		vanilla.Handle(test.NewDiscoveryClientHandler())

		provider, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(kubeconfigForMockServers(s.T(), "openshift", map[string]*test.MockServer{
				"openshift": openshift,
				"vanilla":   vanilla,
			}))
			return c
		}(),
		)
		s.Require().NoError(err, "Expected no error creating multi-context provider")
		s.T().Cleanup(provider.Close)

		hasGVK, err := hasDiscoveredProject(s.T().Context(), NewClusterInspector(provider, config.BaseDefault()))
		s.Require().NoError(err)
		s.True(hasGVK, "Expected Project GVK when at least one target is OpenShift")
	})

	s.Run("returns false when no target has the GVK", func() {
		a := test.NewMockServer()
		s.T().Cleanup(a.Close)
		a.Handle(test.NewDiscoveryClientHandler())

		b := test.NewMockServer()
		s.T().Cleanup(b.Close)
		b.Handle(test.NewDiscoveryClientHandler())

		provider, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(kubeconfigForMockServers(s.T(), "a", map[string]*test.MockServer{
				"a": a,
				"b": b,
			}))
			return c
		}(),
		)
		s.Require().NoError(err, "Expected no error creating multi-context provider")
		s.T().Cleanup(provider.Close)

		hasGVK, err := hasDiscoveredProject(s.T().Context(), NewClusterInspector(provider, config.BaseDefault()))
		s.True(api.IsNotFound(err), "Expected no Project group/version: %v", err)
		s.False(hasGVK, "Expected no Project GVK when no target is OpenShift")
	})

	s.Run("does not fail open when the parent context is canceled", func() {
		a := test.NewMockServer()
		s.T().Cleanup(a.Close)
		a.Handle(test.NewDiscoveryClientHandler())

		b := test.NewMockServer()
		s.T().Cleanup(b.Close)
		b.Handle(test.NewDiscoveryClientHandler())

		provider, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(kubeconfigForMockServers(s.T(), "a", map[string]*test.MockServer{
				"a": a,
				"b": b,
			}))
			return c
		}(),
		)
		s.Require().NoError(err, "Expected no error creating multi-context provider")
		s.T().Cleanup(provider.Close)

		ctx, cancel := context.WithCancel(s.T().Context())
		cancel()

		hasGVK, err := hasDiscoveredProject(ctx, NewClusterInspector(provider, config.BaseDefault()))
		s.False(hasGVK)
		s.Error(err)
	})

	s.Run("returns true without waiting for a hanging target", func() {
		openshift := test.NewMockServer()
		s.T().Cleanup(openshift.Close)
		openshift.Handle(test.NewInOpenShiftHandler())

		hang := make(chan struct{})
		hanging := test.NewMockServer()
		// Unblock the handler before MockServer.Close, which waits for in-flight requests.
		s.T().Cleanup(hanging.Close)
		s.T().Cleanup(func() { close(hang) })
		hanging.Handle(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			<-hang
		}))

		provider, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(kubeconfigForMockServers(s.T(), "openshift", map[string]*test.MockServer{
				"openshift": openshift,
				"hanging":   hanging,
			}))
			return c
		}(),
		)
		s.Require().NoError(err, "Expected no error creating multi-context provider")
		s.T().Cleanup(provider.Close)

		start := time.Now()
		has, err := hasDiscoveredProject(s.T().Context(), NewClusterInspector(provider, config.BaseDefault()))
		s.Require().NoError(err)
		s.True(has, "Expected Project GVK from the OpenShift target")
		s.Less(time.Since(start), 2*time.Second, "Expected to return before the hanging target's discovery timeout")
	})
}

func hasDiscoveredProject(ctx context.Context, inspector api.ClusterInspector) (bool, error) {
	return inspector.Discovery().ServerResourcesForGroupVersion(ctx, "project.openshift.io/v1").Any(func(list *metav1.APIResourceList) bool {
		for _, resource := range list.APIResources {
			if resource.Kind == "Project" {
				return true
			}
		}
		return false
	})
}

func kubeconfigForMockServers(t *testing.T, currentContext string, servers map[string]*test.MockServer) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	for name, srv := range servers {
		cluster := clientcmdapi.NewCluster()
		cluster.Server = srv.Config().Host
		cfg.Clusters[name] = cluster
		cfg.AuthInfos[name] = clientcmdapi.NewAuthInfo()
		ctx := clientcmdapi.NewContext()
		ctx.Cluster = name
		ctx.AuthInfo = name
		cfg.Contexts[name] = ctx
	}
	cfg.CurrentContext = currentContext
	return test.KubeconfigFile(t, cfg)
}

func (s *ProviderKubeconfigTestSuite) TestGetTargets() {
	s.Run("GetTargets returns all contexts defined in kubeconfig", func() {
		targets, err := s.provider.GetTargets(s.T().Context())
		s.Require().NoError(err, "Expected no error from GetTargets")
		s.NotEmpty(targets, "Expected at least one target from GetTargets")
		s.Contains(targets, "fake-context", "Expected fake-context in targets from GetTargets")
	})
}

func (s *ProviderKubeconfigTestSuite) TestGetDerivedKubernetes() {
	s.Run("GetDerivedKubernetes returns Kubernetes for valid context", func() {
		k8s, err := s.provider.GetDerivedKubernetes(s.T().Context(), "fake-context")
		s.Require().NoError(err, "Expected no error from GetDerivedKubernetes with valid context")
		s.NotNil(k8s, "Expected Kubernetes from GetDerivedKubernetes with valid context")
	})
	s.Run("GetDerivedKubernetes returns Kubernetes for empty context (default)", func() {
		k8s, err := s.provider.GetDerivedKubernetes(s.T().Context(), "")
		s.Require().NoError(err, "Expected no error from GetDerivedKubernetes with empty context")
		s.NotNil(k8s, "Expected Kubernetes from GetDerivedKubernetes with empty context")
	})
	s.Run("GetDerivedKubernetes returns error for invalid context", func() {
		k8s, err := s.provider.GetDerivedKubernetes(s.T().Context(), "invalid-context")
		s.Require().Error(err, "Expected error from GetDerivedKubernetes with invalid context")
		s.ErrorContainsf(err, `context "invalid-context" does not exist`, "Expected context does not exist error, got: %v", err)
		s.Nil(k8s, "Expected no Kubernetes from GetDerivedKubernetes with invalid context")
	})
}

func (s *ProviderKubeconfigTestSuite) TestGetDefaultTarget() {
	s.Run("GetDefaultTarget returns current-context defined in kubeconfig", func() {
		s.Equal("fake-context", s.provider.GetDefaultTarget(), "Expected fake-context as default target")
	})
}

func (s *ProviderKubeconfigTestSuite) TestEmptyCurrentContext() {
	s.Run("with single context auto-selects it as default target", func() {
		kubeconfig := test.KubeConfigFake()
		kubeconfig.CurrentContext = ""
		provider, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(test.KubeconfigFile(s.T(), kubeconfig))
			return c
		}())
		s.Require().NoError(err, "Expected no error creating provider with empty current-context and single context")
		s.Equal("fake-context", provider.GetDefaultTarget(), "Expected auto-selected fake-context as default target")
	})
	s.Run("with multiple contexts returns error", func() {
		kubeconfig := test.KubeConfigFake()
		kubeconfig.CurrentContext = ""
		kubeconfig.Contexts["another-context"] = clientcmdapi.NewContext()
		_, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(test.KubeconfigFile(s.T(), kubeconfig))
			return c
		}())
		s.Require().Error(err, "Expected error creating provider with empty current-context and multiple contexts")
		s.ErrorContains(err, "current-context is not set")
		s.ErrorContains(err, "kubectl config use-context")
	})
}

func (s *ProviderKubeconfigTestSuite) TestGetTargetParameterName() {
	s.Equal("context", s.provider.GetTargetParameterName(), "Expected context as target parameter name")
}

func (s *ProviderKubeconfigTestSuite) TestConcurrentReads() {
	s.Run("all read-only methods can be called concurrently without racing", func() {
		const goroutines = 20
		var wg sync.WaitGroup
		start := make(chan struct{})

		ops := []func(){
			func() { _, _ = s.provider.GetTargets(context.Background()) },
			func() { _ = s.provider.GetDefaultTarget() },
			func() { _ = s.provider.IsMultiTarget() },
			func() {
				_, _ = hasDiscoveredProject(s.T().Context(), NewClusterInspector(s.provider, config.BaseDefault()))
			},
			func() { _, _ = s.provider.GetDerivedKubernetes(context.Background(), "fake-context") },
			func() { _ = s.provider.GetTargetParameterName() },
		}

		wg.Add(goroutines)
		for i := range goroutines {
			op := ops[i%len(ops)]
			go func() {
				defer wg.Done()
				<-start
				op()
			}()
		}
		close(start)
		wg.Wait()
	})
}

func (s *ProviderKubeconfigTestSuite) TestConcurrentLazyManagerInit() {
	s.Run("concurrent GetDerivedKubernetes for unitialized contexts does not race", func() {
		// Build a kubeconfig with several valid but unitialized contexts.
		// Calling GetDerivedKubernetes for them simultaneusly exercises the write-lock
		// upgrade path inside managerForContext.
		kubeconfig := test.KubeConfigFake()
		const extraContexts = 5
		for i := range extraContexts {
			ctx := clientcmdapi.NewContext()
			ctx.Cluster = "fake"
			ctx.AuthInfo = "fake"
			kubeconfig.Contexts[fmt.Sprintf("lazy-context-%d", i)] = ctx
		}

		provider, err := NewProvider(s.T().Context(), func() *config.Config {
			c := config.New()
			c.KubeConfig.SetForTest(test.KubeconfigFile(s.T(), kubeconfig))
			return c
		}())
		s.Require().NoError(err, "Expected no error creating provider")

		const goroutines = 20
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(goroutines)
		for i := range goroutines {
			name := fmt.Sprintf("lazy-context-%d", i%extraContexts)
			go func() {
				defer wg.Done()
				<-start
				_, _ = provider.GetDerivedKubernetes(context.Background(), name)
			}()
		}
		close(start)
		wg.Wait()
	})
}

func (s *ProviderKubeconfigTestSuite) TestWatchTargetsWithConcurrentReaders() {
	s.Run("reset via WatchTargets does not race with concurrent reads", func() {
		s.T().Setenv("KUBECONFIG_DEBOUNCE_WINDOW_MS", "10")
		s.T().Setenv("CLUSTER_STATE_POLL_INTERVAL_MS", "50")
		s.T().Setenv("CLUSTER_STATE_DEBOUNCE_WINDOW_MS", "10")

		kubeconfig := test.KubeConfigFake()
		const extraContexts = 5
		for i := range extraContexts {
			ctx := clientcmdapi.NewContext()
			ctx.Cluster = "fake"
			ctx.AuthInfo = "fake"
			kubeconfig.Contexts[fmt.Sprintf("lazy-context-%d", i)] = ctx
		}

		kubeconfigPath := test.KubeconfigFile(s.T(), kubeconfig)
		cfg, err := config.ReadToml(s.T().Context(), nil)
		s.Require().NoError(err)
		cfg.KubeConfig.SetForTest(kubeconfigPath)
		provider, err := NewProvider(s.T().Context(), cfg)
		s.Require().NoError(err, "Expected no error creating provider")
		s.T().Cleanup(provider.Close)

		callback, waitForCallback := CallbackWaiter()
		provider.WatchTargets(s.T().Context(), McpReloaderFromCallback(callback))

		const readers = 10
		stop := make(chan struct{})
		var readerWg sync.WaitGroup
		readerWg.Add(readers)

		for range readers {
			go func() {
				defer readerWg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						_, _ = provider.GetTargets(context.Background())
						_ = provider.GetDefaultTarget()
						_ = provider.IsMultiTarget()
						_, _ = hasDiscoveredProject(s.T().Context(), NewClusterInspector(provider, cfg))
						_, _ = provider.GetDerivedKubernetes(context.Background(), "fake-context")
					}
				}
			}()
		}

		for i := range extraContexts {
			kubeconfig.CurrentContext = fmt.Sprintf("lazy-context-%d", i)
			s.Require().NoError(clientcmd.WriteToFile(*kubeconfig, kubeconfigPath))
			s.Require().NoError(waitForCallback(5 * time.Second))
		}

		close(stop)
		readerWg.Wait()
	})
}

func (s *ProviderKubeconfigTestSuite) TestCloseDuringKubeconfigReload() {
	s.Run("close does not race an in-flight kubeconfig reload", func() {
		s.T().Setenv("KUBECONFIG_DEBOUNCE_WINDOW_MS", "1")
		s.T().Setenv("CLUSTER_STATE_POLL_INTERVAL_MS", "3600000")
		s.T().Setenv("CLUSTER_STATE_DEBOUNCE_WINDOW_MS", "3600000")

		mockServer := test.NewMockServer()
		s.T().Cleanup(mockServer.Close)
		// Slow discovery so Close overlaps reset instead of landing between reloads.
		mockServer.Handle(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			time.Sleep(15 * time.Millisecond)
		}))
		mockServer.Handle(test.NewDiscoveryClientHandler())

		kubeconfig := mockServer.Kubeconfig()
		for i := range 3 {
			name := fmt.Sprintf("context-%d", i)
			kubeconfig.Contexts[name] = clientcmdapi.NewContext()
			kubeconfig.Contexts[name].Cluster = "fake"
			kubeconfig.Contexts[name].AuthInfo = "fake"
		}
		kubeconfigPath := test.KubeconfigFile(s.T(), kubeconfig)

		cfg, err := config.ReadToml(s.T().Context(), nil)
		s.Require().NoError(err)
		cfg.KubeConfig.SetForTest(kubeconfigPath)
		provider, err := NewProvider(s.T().Context(), cfg)
		s.Require().NoError(err)

		var inflight atomic.Int32
		reloaded := make(chan struct{}, 1)
		provider.WatchTargets(s.T().Context(), NewMcpReloader(func(fn func() error) error {
			inflight.Add(1)
			defer inflight.Add(-1)
			return fn()
		}, func() error {
			select {
			case reloaded <- struct{}{}:
			default:
			}
			return nil
		}))

		stop := make(chan struct{})
		var writer sync.WaitGroup
		writer.Add(1)
		go func() {
			defer writer.Done()
			i := 0
			for {
				select {
				case <-stop:
					return
				default:
					kubeconfig.CurrentContext = fmt.Sprintf("context-%d", i%3)
					_ = clientcmd.WriteToFile(*kubeconfig, kubeconfigPath)
					i++
					time.Sleep(time.Millisecond)
				}
			}
		}()

		select {
		case <-reloaded:
		case <-time.After(5 * time.Second):
			close(stop)
			writer.Wait()
			s.Fail("kubeconfig reload did not run")
			return
		}

		s.NotPanics(provider.Close, "Close raced with kubeconfig reload")
		close(stop)
		writer.Wait()
		s.Eventually(func() bool {
			return inflight.Load() == 0
		}, 10*time.Second, 10*time.Millisecond, "reload did not finish after Close")
		s.NotPanics(provider.Close, "second Close should be safe")
	})
}

func (s *ProviderKubeconfigTestSuite) TestReloadConfigDoesNotRebuild() {
	bad := config.New()
	bad.KubeConfig.SetForTest("/no/such/kubeconfig")
	s.Run("reload publishes config without rebuilding managers", func() {
		err := s.provider.ReloadConfig(s.T().Context(), bad)
		s.NoError(err)
	})
	s.Run("previous managers still serve after reload", func() {
		k8s, err := s.provider.GetDerivedKubernetes(s.T().Context(), s.provider.GetDefaultTarget())
		s.NoError(err)
		s.NotNil(k8s)
	})
}

func TestProviderKubeconfig(t *testing.T) {
	suite.Run(t, new(ProviderKubeconfigTestSuite))
}
