package http

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/mcp"
	"github.com/containers/kubernetes-mcp-server/pkg/oauth"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/stretchr/testify/suite"
	"golang.org/x/sync/errgroup"
	"k8s.io/klog/v2"
	"k8s.io/klog/v2/textlogger"
)

type BaseHttpSuite struct {
	suite.Suite
	MockServer      *test.MockServer
	Config          *config.Config
	Logger          logr.Logger
	mcpServer       *mcp.Server
	OidcProvider    *oidc.Provider
	OAuthState      *oauth.State
	timeoutCancel   context.CancelFunc
	StopServer      context.CancelFunc
	WaitForShutdown func() error
}

func (s *BaseHttpSuite) SetupTest() {
	http.DefaultClient.Timeout = 10 * time.Second
	s.MockServer = test.NewMockServer()
	s.MockServer.Handle(test.NewDiscoveryClientHandler())
	s.Config = config.New()
	s.Config.KubeConfig.SetForTest(s.MockServer.KubeconfigFile(s.T()))
}

func (s *BaseHttpSuite) StartServer() {
	// Stop any previously started server so multiple StartServer calls in the same test do not leak resources.
	s.stopRunningServer()

	tcpAddr, err := test.RandomPortAddress()
	s.Require().NoError(err, "Expected no error getting random port address")
	s.Config.Port.SetForTest(strconv.Itoa(tcpAddr.Port))

	s.OAuthState = oauth.NewState(oauth.SnapshotFromConfig(s.Config, s.OidcProvider, nil))
	provider, err := kubernetes.NewProvider(s.T().Context(), s.Config, kubernetes.WithTokenExchange(s.OAuthState))
	s.Require().NoError(err, "Expected no error creating kubernetes target provider")
	s.mcpServer, err = mcp.NewServer(s.T().Context(), mcp.Configuration{Config: s.Config}, provider)
	s.Require().NoError(err, "Expected no error creating MCP server")
	s.Require().NotNil(s.mcpServer, "MCP server should not be nil")
	var timeoutCtx, cancelCtx context.Context
	timeoutCtx, s.timeoutCancel = context.WithTimeout(s.T().Context(), 10*time.Second)
	group, gc := errgroup.WithContext(timeoutCtx)
	cancelCtx, s.StopServer = context.WithCancel(gc)
	if s.Logger.GetSink() != nil {
		cancelCtx = klog.NewContext(cancelCtx, s.Logger)
	}
	group.Go(func() error {
		return Serve(cancelCtx, s.mcpServer, config.NewConfigState(s.Config), s.OAuthState)
	})
	s.WaitForShutdown = group.Wait
	s.Require().NoError(test.WaitForServer(tcpAddr), "HTTP server did not start in time")
	s.Require().NoError(test.WaitForHealthz(tcpAddr), "HTTP server /healthz endpoint did not respond with non-404 in time")
}

func (s *BaseHttpSuite) TearDownTest() {
	s.MockServer.Close()
	s.stopRunningServer()
}

// stopRunningServer cancels the running HTTP server, waits for the Serve goroutine to return,
// and releases the associated resources. Safe to call when no server has been started yet
// and idempotent across repeated invocations. StartServer assigns mcpServer, timeoutCancel,
// StopServer and WaitForShutdown as a group, so checking StopServer alone is sufficient.
func (s *BaseHttpSuite) stopRunningServer() {
	if s.StopServer == nil {
		return
	}
	s.StopServer()
	s.Require().NoError(s.WaitForShutdown(), "HTTP server did not shut down gracefully")
	s.mcpServer.Close()
	s.timeoutCancel()
	s.StopServer = nil
	s.WaitForShutdown = nil
	s.mcpServer = nil
	s.timeoutCancel = nil
}

type httpContext struct {
	klogState       klog.State
	logger          logr.Logger
	mockServer      *test.MockServer
	LogBuffer       test.SyncBuffer
	HttpAddress     string             // HTTP server address
	timeoutCancel   context.CancelFunc // Release resources if test completes before the timeout
	StopServer      context.CancelFunc
	WaitForShutdown func() error
	Config          *config.Config
	OidcProvider    *oidc.Provider
	OAuthState      *oauth.State
}

func (c *httpContext) beforeEach(t *testing.T) {
	t.Helper()
	http.DefaultClient.Timeout = 10 * time.Second
	if c.Config == nil {
		c.Config = config.New()
	}
	c.mockServer = test.NewMockServer()
	// Fake Kubernetes configuration
	c.Config.KubeConfig.SetForTest(c.mockServer.KubeconfigFile(t))
	// Capture logging
	c.klogState = klog.CaptureState()
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	klog.InitFlags(flags)
	_ = flags.Set("v", "5")
	c.logger = textlogger.NewLogger(textlogger.NewConfig(textlogger.Verbosity(5), textlogger.Output(&c.LogBuffer)))
	// Start server in random port
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("Failed to find random port for HTTP server: %v", err)
	}
	c.HttpAddress = ln.Addr().String()
	if randomPortErr := ln.Close(); randomPortErr != nil {
		t.Fatalf("Failed to close random port listener: %v", randomPortErr)
	}
	c.Config.Port.SetForTest(fmt.Sprintf("%d", ln.Addr().(*net.TCPAddr).Port))
	c.OAuthState = oauth.NewState(oauth.SnapshotFromConfig(c.Config, c.OidcProvider, nil))
	provider, err := kubernetes.NewProvider(t.Context(), c.Config, kubernetes.WithTokenExchange(c.OAuthState))
	if err != nil {
		t.Fatalf("Failed to create kubernetes target provider: %v", err)
	}
	mcpServer, err := mcp.NewServer(t.Context(), mcp.Configuration{Config: c.Config}, provider)
	if err != nil {
		t.Fatalf("Failed to create MCP server: %v", err)
	}
	var timeoutCtx, cancelCtx context.Context
	timeoutCtx, c.timeoutCancel = context.WithTimeout(t.Context(), 10*time.Second)
	group, gc := errgroup.WithContext(timeoutCtx)
	cancelCtx, c.StopServer = context.WithCancel(gc)
	group.Go(func() error {
		return Serve(klog.NewContext(cancelCtx, c.logger), mcpServer, config.NewConfigState(c.Config), c.OAuthState)
	})
	c.WaitForShutdown = group.Wait
	// Loopback reaches the server for every bind address these tests use (127.0.0.1, 0.0.0.0, ::)
	serverAddr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ln.Addr().(*net.TCPAddr).Port}
	if err := test.WaitForServer(serverAddr); err != nil {
		// afterEach is not deferred yet, so clean up before Fatalf
		c.afterEach(t)
		t.Fatalf("HTTP server did not start: %v", err)
	}
}

func (c *httpContext) afterEach(t *testing.T) {
	t.Helper()
	c.mockServer.Close()
	c.StopServer()
	err := c.WaitForShutdown()
	if err != nil {
		t.Errorf("HTTP server did not shut down gracefully: %v", err)
	}
	c.timeoutCancel()
	c.klogState.Restore()
	_ = os.Setenv("KUBECONFIG", "")
}

func testCase(t *testing.T, test func(c *httpContext)) {
	testCaseWithContext(t, &httpContext{}, test)
}

func testCaseWithContext(t *testing.T, httpCtx *httpContext, test func(c *httpContext)) {
	httpCtx.beforeEach(t)
	defer httpCtx.afterEach(t)
	test(httpCtx)
}

type OidcTestServer struct {
	*rsa.PrivateKey
	*oidc.Provider
	*httptest.Server
	TokenEndpointHandler http.HandlerFunc
}

func NewOidcTestServer(t *testing.T) (oidcTestServer *OidcTestServer) {
	t.Helper()
	var err error
	oidcTestServer = &OidcTestServer{}
	oidcTestServer.PrivateKey, err = rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("failed to generate private key for oidc: %v", err)
	}
	oidcServer := &oidctest.Server{
		Algorithms: []string{oidc.RS256, oidc.ES256},
		PublicKeys: []oidctest.PublicKey{
			{
				PublicKey: oidcTestServer.Public(),
				KeyID:     "test-oidc-key-id",
				Algorithm: oidc.RS256,
			},
		},
	}
	oidcTestServer.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" && oidcTestServer.TokenEndpointHandler != nil {
			oidcTestServer.TokenEndpointHandler.ServeHTTP(w, r)
			return
		}
		oidcServer.ServeHTTP(w, r)
	}))
	oidcServer.SetIssuer(oidcTestServer.URL)
	oidcTestServer.Provider, err = oidc.NewProvider(t.Context(), oidcTestServer.URL)
	if err != nil {
		t.Fatalf("failed to create OIDC provider: %v", err)
	}
	return
}

func TestGracefulShutdown(t *testing.T) {
	testCase(t, func(ctx *httpContext) {
		ctx.StopServer()
		err := ctx.WaitForShutdown()
		t.Run("Stops gracefully", func(t *testing.T) {
			if err != nil {
				t.Errorf("Expected graceful shutdown, but got error: %v", err)
			}
		})
		t.Run("Stops on context cancel", func(t *testing.T) {
			if !strings.Contains(ctx.LogBuffer.String(), "Context cancelled, initiating graceful shutdown") {
				t.Errorf("Context cancelled, initiating graceful shutdown, got: %s", ctx.LogBuffer.String())
			}
		})
		t.Run("Starts server shutdown", func(t *testing.T) {
			if !strings.Contains(ctx.LogBuffer.String(), "Shutting down HTTP server gracefully") {
				t.Errorf("Expected graceful shutdown log, got: %s", ctx.LogBuffer.String())
			}
		})
		t.Run("Server shutdown completes", func(t *testing.T) {
			if !strings.Contains(ctx.LogBuffer.String(), "HTTP server shutdown complete") {
				t.Errorf("Expected HTTP server shutdown completed log, got: %s", ctx.LogBuffer.String())
			}
		})
	})
}

func TestHealthCheck(t *testing.T) {
	testCase(t, func(ctx *httpContext) {
		t.Run("Exposes health check endpoint at /healthz", func(t *testing.T) {
			resp, err := http.Get(fmt.Sprintf("http://%s/healthz", ctx.HttpAddress))
			if err != nil {
				t.Fatalf("Failed to get health check endpoint: %v", err)
			}
			t.Cleanup(func() { _ = resp.Body.Close() })
			if resp.StatusCode != http.StatusOK {
				t.Errorf("Expected HTTP 200 OK, got %d", resp.StatusCode)
			}
		})
	})
	// Health exposed even when require Authorization
	testCaseWithContext(t, &httpContext{Config: func() *config.Config {
		c := config.New()
		c.Port.SetForTest("8080")
		c.RequireOAuth.SetForTest(true)
		c.ClusterProviderStrategy.SetForTest(config.ClusterProviderKubeConfig)
		return c
	}()}, func(ctx *httpContext) {
		resp, err := http.Get(fmt.Sprintf("http://%s/healthz", ctx.HttpAddress))
		if err != nil {
			t.Fatalf("Failed to get health check endpoint with OAuth: %v", err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		t.Run("Health check with OAuth returns HTTP 200 OK", func(t *testing.T) {
			if resp.StatusCode != http.StatusOK {
				t.Errorf("Expected HTTP 200 OK, got %d", resp.StatusCode)
			}
		})
	})
}

func TestBindAddress(t *testing.T) {
	t.Run("binds to specified address", func(t *testing.T) {
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("127.0.0.1")
			return c
		}()}, func(ctx *httpContext) {
			loopbackAddr := net.JoinHostPort("127.0.0.1", ctx.Config.Port.Get())
			resp, err := http.Get(fmt.Sprintf("http://%s/healthz", loopbackAddr))
			if err != nil {
				t.Fatalf("Failed to reach server on bound address: %v", err)
			}
			t.Cleanup(func() { _ = resp.Body.Close() })
			if resp.StatusCode != http.StatusOK {
				t.Errorf("Expected HTTP 200 OK, got %d", resp.StatusCode)
			}
		})
	})
	t.Run("warns when on 0.0.0.0 without TLS or OAuth", func(t *testing.T) {
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			return c
		}()}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if !strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected warning about listening on all interfaces, got: %s", logStr)
			}
		})
	})
	t.Run("warns when on :: without TLS or OAuth", func(t *testing.T) {
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("::")
			return c
		}()}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if !strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected warning about listening on all interfaces, got: %s", logStr)
			}
		})
	})
	t.Run("no warning when on 127.0.0.1", func(t *testing.T) {
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("127.0.0.1")
			return c
		}()}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no warning about listening on all interfaces for 127.0.0.1, got: %s", logStr)
			}
		})
	})
	t.Run("no warning when TLS is configured", func(t *testing.T) {
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			c.TLSCert.SetForTest("/dummy-cert.pem")
			return c
		}()}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no warning when TLS cert is configured, got: %s", logStr)
			}
		})
	})
	t.Run("no warning when OAuth is enabled", func(t *testing.T) {
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			c.Port.SetForTest("8080")
			c.RequireOAuth.SetForTest(true)
			c.ClusterProviderStrategy.SetForTest(config.ClusterProviderKubeConfig)
			return c
		}()}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no warning when OAuth is enabled, got: %s", logStr)
			}
		})
	})
	t.Run("warns when metrics_port is on 0.0.0.0 even with TLS", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			c.TLSCert.SetForTest("/dummy-cert.pem")
			c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
			return c
		}(),
		}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if !strings.Contains(logStr, "Metrics server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected warning about metrics server listening on all interfaces, got: %s", logStr)
			}
			if strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no main-server warning when TLS cert is configured, got: %s", logStr)
			}
		})
	})
	t.Run("warns when metrics_port is on 0.0.0.0 even with OAuth", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			c.Port.SetForTest("8080")
			c.RequireOAuth.SetForTest(true)
			c.ClusterProviderStrategy.SetForTest(config.ClusterProviderKubeConfig)
			c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
			return c
		}(),
		}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if !strings.Contains(logStr, "Metrics server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected warning about metrics server listening on all interfaces, got: %s", logStr)
			}
			if strings.Contains(logStr, "HTTP server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no main-server warning when OAuth is enabled, got: %s", logStr)
			}
		})
	})
	t.Run("no metrics warning when metrics_port is on 127.0.0.1", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("127.0.0.1")
			c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
			return c
		}(),
		}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if strings.Contains(logStr, "Metrics server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no metrics warning for 127.0.0.1, got: %s", logStr)
			}
		})
	})
	t.Run("metrics server uses metrics_bind_address instead of bind_address", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
			c.MetricsBindAddress.SetForTest("127.0.0.1")
			return c
		}(),
		}, func(ctx *httpContext) {
			if err := test.WaitForServer(metricsAddr); err != nil {
				t.Fatalf("Metrics server did not start in time: %v", err)
			}
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			wantAddr := fmt.Sprintf(`server.addr="127.0.0.1:%d"`, metricsAddr.Port)
			if !strings.Contains(logStr, "Metrics server starting") || !strings.Contains(logStr, wantAddr) {
				t.Errorf("Expected metrics server to start on %s, got: %s", wantAddr, logStr)
			}
		})
	})
	t.Run("no metrics warning when metrics_bind_address is 127.0.0.1 and bind_address is 0.0.0.0", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("0.0.0.0")
			c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
			c.MetricsBindAddress.SetForTest("127.0.0.1")
			return c
		}(),
		}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if strings.Contains(logStr, "Metrics server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected no metrics warning when metrics_bind_address is 127.0.0.1, got: %s", logStr)
			}
		})
	})
	t.Run("warns when metrics_bind_address is 0.0.0.0 and bind_address is 127.0.0.1", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}
		testCaseWithContext(t, &httpContext{Config: func() *config.Config {
			c := config.New()
			c.BindAddress.SetForTest("127.0.0.1")
			c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
			c.MetricsBindAddress.SetForTest("0.0.0.0")
			return c
		}(),
		}, func(ctx *httpContext) {
			ctx.StopServer()
			_ = ctx.WaitForShutdown()
			logStr := ctx.LogBuffer.String()
			if !strings.Contains(logStr, "Metrics server is listening on all interfaces without TLS or authentication") {
				t.Errorf("Expected warning about metrics server listening on all interfaces, got: %s", logStr)
			}
		})
	})
}

func TestMiddlewareLogging(t *testing.T) {
	testCase(t, func(ctx *httpContext) {
		_, _ = http.Get(fmt.Sprintf("http://%s/.well-known/oauth-protected-resource", ctx.HttpAddress))
		t.Run("Logs HTTP requests and responses", func(t *testing.T) {
			logStr := ctx.LogBuffer.String()
			if !strings.Contains(logStr, "HTTP request completed") {
				t.Errorf("Expected log entry for HTTP request completed, got: %s", logStr)
			}
			if !strings.Contains(logStr, `url.path="/.well-known/oauth-protected-resource"`) {
				t.Errorf("Expected log to contain url.path, got: %s", logStr)
			}
			if !strings.Contains(logStr, "http.response.status_code=404") {
				t.Errorf("Expected log to contain status code 404, got: %s", logStr)
			}
		})
		t.Run("Logs HTTP request duration", func(t *testing.T) {
			expected := `duration="(.+?)"`
			m := regexp.MustCompile(expected).FindStringSubmatch(ctx.LogBuffer.String())
			if len(m) != 2 {
				t.Fatalf("Expected log entry to contain duration, got %s", ctx.LogBuffer.String())
			}
			duration, err := time.ParseDuration(m[1])
			if err != nil {
				t.Fatalf("Failed to parse duration from log entry: %v", err)
			}
			if duration < 0 {
				t.Errorf("Expected duration to be non-negative, got %v", duration)
			}
		})
	})
}

func TestMetricsPort(t *testing.T) {
	t.Run("metrics and stats served on separate port when metrics_port is set", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}

		testCaseWithContext(t, &httpContext{
			Config: func() *config.Config {
				c := config.New()
				c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
				c.ClusterProviderStrategy.SetForTest(config.ClusterProviderKubeConfig)
				return c
			}(),
		}, func(ctx *httpContext) {
			if err := test.WaitForServer(metricsAddr); err != nil {
				t.Fatalf("Metrics server did not start in time: %v", err)
			}

			assertEndpoint := func(addr, path string, wantStatus int) {
				t.Helper()
				resp, err := http.Get(fmt.Sprintf("http://%s%s", addr, path))
				if err != nil {
					t.Fatalf("Failed to get %s from %s: %v", path, addr, err)
				}
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode != wantStatus {
					t.Errorf("GET %s on %s: expected %d, got %d", path, addr, wantStatus, resp.StatusCode)
				}
			}

			assertEndpoint(metricsAddr.String(), "/metrics", http.StatusOK)
			assertEndpoint(metricsAddr.String(), "/stats", http.StatusOK)
			assertEndpoint(metricsAddr.String(), "/healthz", http.StatusOK)
			assertEndpoint(ctx.HttpAddress, "/metrics", http.StatusNotFound)
			assertEndpoint(ctx.HttpAddress, "/stats", http.StatusNotFound)
			assertEndpoint(ctx.HttpAddress, "/healthz", http.StatusOK)
		})
	})

	t.Run("all endpoints on main port when metrics_port is not set", func(t *testing.T) {
		testCase(t, func(ctx *httpContext) {
			assertEndpoint := func(addr, path string, wantStatus int) {
				t.Helper()
				resp, err := http.Get(fmt.Sprintf("http://%s%s", addr, path))
				if err != nil {
					t.Fatalf("Failed to get %s from %s: %v", path, addr, err)
				}
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode != wantStatus {
					t.Errorf("GET %s on %s: expected %d, got %d", path, addr, wantStatus, resp.StatusCode)
				}
			}

			assertEndpoint(ctx.HttpAddress, "/metrics", http.StatusOK)
			assertEndpoint(ctx.HttpAddress, "/stats", http.StatusOK)
		})
	})

	t.Run("graceful shutdown stops both servers", func(t *testing.T) {
		metricsAddr, err := test.RandomPortAddress()
		if err != nil {
			t.Fatalf("Failed to find random port for metrics server: %v", err)
		}

		testCaseWithContext(t, &httpContext{
			Config: func() *config.Config {
				c := config.New()
				c.MetricsPort.SetForTest(strconv.Itoa(metricsAddr.Port))
				c.ClusterProviderStrategy.SetForTest(config.ClusterProviderKubeConfig)
				return c
			}(),
		}, func(ctx *httpContext) {
			ctx.StopServer()
			err := ctx.WaitForShutdown()
			if err != nil {
				t.Errorf("Expected graceful shutdown, but got error: %v", err)
			}
		})
	})
}

func TestMetricsPathLabel(t *testing.T) {
	t.Run("metricsPath keeps known routes and folds everything else", func(t *testing.T) {
		cases := map[string]string{
			"/mcp":     "/mcp",
			"/healthz": "/healthz",
			"/stats":   "/stats",
			"/metrics": "/metrics",
			"/.well-known/oauth-protected-resource/mcp": "/.well-known/*",
			"/":                                 "other",
			"":                                  "other",
			"/mcp/":                             "other",
			"/MCP":                              "other",
			"/scan/1":                           "other",
			"/\xc0\xae\xc0\xae/windows/win.ini": "other",
		}
		for in, want := range cases {
			if got := metricsPath(in); got != want {
				t.Errorf("metricsPath(%q) = %q, want %q", in, got, want)
			}
		}
	})
	t.Run("getHTTPRoute shares the known routes and keeps the raw path otherwise", func(t *testing.T) {
		cases := map[string]string{
			"/mcp":     "/mcp",
			"/metrics": "/metrics",
			"/.well-known/oauth-protected-resource/mcp": "/.well-known/*",
			"/mcp/":   "/mcp/",
			"/scan/1": "/scan/1",
		}
		for in, want := range cases {
			if got := getHTTPRoute(in); got != want {
				t.Errorf("getHTTPRoute(%q) = %q, want %q", in, got, want)
			}
		}
	})
	t.Run("metricsMethod keeps standard methods and folds everything else", func(t *testing.T) {
		for _, m := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "CONNECT", "OPTIONS", "TRACE"} {
			if got := metricsMethod(m); got != m {
				t.Errorf("metricsMethod(%q) = %q, want %q", m, got, m)
			}
		}
		for _, m := range []string{"get", "PROPFIND", "SCAN1", ""} {
			if got := metricsMethod(m); got != "_OTHER" {
				t.Errorf("metricsMethod(%q) = %q, want _OTHER", m, got)
			}
		}
	})
	t.Run("/metrics survives invalid UTF-8 and high-cardinality paths", func(t *testing.T) {
		testCase(t, func(ctx *httpContext) {
			get := func(path string) {
				t.Helper()
				resp, err := http.Get(fmt.Sprintf("http://%s%s", ctx.HttpAddress, path))
				if err != nil {
					t.Fatalf("GET %s: %v", path, err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
			// Overlong UTF-8 ".." from #1587; net/http decodes it to invalid UTF-8.
			get("/%C0%AE%C0%AE/%C0%AE%C0%AE/windows/win.ini")
			// More distinct paths than the SDK's default cardinality limit (2000).
			for i := 0; i < 2100; i++ {
				get(fmt.Sprintf("/scan/%d", i))
			}
			get("/mcp")
			for i := 0; i < 3; i++ {
				req, err := http.NewRequest(fmt.Sprintf("SCAN%d", i), fmt.Sprintf("http://%s/mcp", ctx.HttpAddress), nil)
				if err != nil {
					t.Fatalf("NewRequest: %v", err)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("SCAN%d /mcp: %v", i, err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}

			resp, err := http.Get(fmt.Sprintf("http://%s/metrics", ctx.HttpAddress))
			if err != nil {
				t.Fatalf("GET /metrics: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /metrics: expected 200, got %d: %s", resp.StatusCode, body)
			}
			out := string(body)
			for _, want := range []string{`url_path="/mcp"`, `url_path="other"`, `http_request_method="_OTHER"`} {
				if !strings.Contains(out, want) {
					t.Errorf("expected /metrics to contain %s", want)
				}
			}
			for _, unwanted := range []string{"/scan/", "otel_metric_overflow", "win.ini", "SCAN0"} {
				if strings.Contains(out, unwanted) {
					t.Errorf("expected /metrics not to contain %q", unwanted)
				}
			}
		})
	})
}
