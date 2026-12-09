package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"k8s.io/klog/v2"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/mcp"
	"github.com/containers/kubernetes-mcp-server/pkg/oauth"
	"github.com/containers/kubernetes-mcp-server/pkg/tlsutil"
)

// tlsErrorFilterWriter filters out noisy TLS handshake errors from health checks
type tlsErrorFilterWriter struct {
	underlying io.Writer
	logger     klog.Logger
}

func (w *tlsErrorFilterWriter) Write(p []byte) (n int, err error) {
	msg := string(p)
	// Filter TLS handshake EOF errors - these are typically from
	// load balancer health checks that just do TCP connects.
	// Log at V(4) instead of discarding silently so they can still be seen
	// when debugging with higher verbosity.
	if strings.Contains(msg, "TLS handshake error") && strings.Contains(msg, "EOF") {
		w.logger.V(4).Info("TLS handshake error (likely health check)", "message", strings.TrimSpace(msg))
		return len(p), nil
	}
	return w.underlying.Write(p)
}

const (
	healthEndpoint  = "/healthz"
	statsEndpoint   = "/stats"
	metricsEndpoint = "/metrics"
	mcpEndpoint     = "/mcp"
)

var (
	infraPathsMetricsSeparate = []string{healthEndpoint}
	infraPathsMetricsTogether = []string{healthEndpoint, metricsEndpoint, statsEndpoint}
)

// isAllInterfaces reports whether a bind address listens on every interface.
func isAllInterfaces(bindAddress string) bool {
	return bindAddress == "0.0.0.0" || bindAddress == "::"
}

func infraPaths(metricsOnSeparatePort bool) []string {
	if metricsOnSeparatePort {
		return infraPathsMetricsSeparate
	}
	return infraPathsMetricsTogether
}

// metricsMiddleware wraps an HTTP handler to record metrics for all requests
func metricsMiddleware(next http.Handler, metrics *mcp.Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}

		next.ServeHTTP(rw, r)

		duration := time.Since(start)
		metrics.GetMetrics().RecordHTTPRequest(r.Context(), metricsMethod(r.Method), metricsPath(r.URL.Path), rw.statusCode, duration)
	})
}

// metricsPath and metricsMethod map a request to bounded url.path and
// http.request.method metric labels. Recording the raw values lets any client,
// authenticated or not, create one series per distinct path or method (#1587):
// once the SDK's per-metric cardinality limit is reached, real traffic is
// folded into the otel_metric_overflow series. Known routes come from
// knownHTTPRoute; every other path is counted as "other".
func metricsPath(path string) string {
	if route, ok := knownHTTPRoute(path); ok {
		return route
	}
	return "other"
}

// metricsMethod keeps the standard HTTP methods and reports any other as
// "_OTHER", as the OpenTelemetry HTTP semantic conventions do.
func metricsMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	}
	return "_OTHER"
}

// responseWriter wraps http.ResponseWriter to capture the status code
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// statsHandler returns an HTTP handler that exposes server statistics as JSON.
func statsHandler(mcpServer *mcp.Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		stats := mcpServer.GetMetrics().GetStats(r.Context())

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(stats); err != nil {
			klogutil.LogInfo(klogutil.FromContext(r.Context()).V(1), "Failed to encode stats response", klogutil.Err(err))
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
	}
}

func Serve(ctx context.Context, mcpServer *mcp.Server, cfgState *config.ConfigState, oauthState *oauth.State) error {
	logger := klogutil.FromContext(ctx)
	// Only fields read below are startup-only; middleware reloads via cfgState.
	staticConfig := cfgState.Load()
	mux := http.NewServeMux()

	// Middlewares read config per request from cfgState so SIGHUP reloads
	// take effect immediately. Listed outermost-first (request flow order).
	wrappedMux := chain(mux,
		RequestMiddleware(cfgState),
		AuthorizationMiddleware(cfgState, oauthState),
		MaxBodyMiddleware(cfgState),
	)
	instrumentedHandler := metricsMiddleware(wrappedMux, mcpServer)

	// Inbound TLS min version and cipher suites are fixed for the process lifetime.
	tlsConfig, err := tlsutil.BuildTLSConfig(staticConfig.TLSMinVersion.Get(), staticConfig.TLSCipherSuites.Get())
	if err != nil {
		return fmt.Errorf("failed to build TLS config: %w", err)
	}

	// Note: WriteTimeout is intentionally omitted — it would kill long-lived
	// Streamable HTTP connections. ReadHeaderTimeout provides Slowloris
	// protection; other timeouts are left at Go defaults since MCP clients
	// maintain persistent connections.
	httpServer := &http.Server{
		Addr:              net.JoinHostPort(staticConfig.BindAddress.Get(), staticConfig.Port.Get()),
		Handler:           instrumentedHandler,
		ReadHeaderTimeout: staticConfig.HTTP.ReadHeaderTimeout.Get(),
		TLSConfig:         tlsConfig,
		// BaseContext propagates the server context (including the klog logger)
		// to all incoming request contexts, so klogutil.FromContext(r.Context())
		// returns the contextual logger rather than the global fallback.
		BaseContext: func(_ net.Listener) context.Context { return ctx },
	}

	// Only set up custom error logger for TLS mode to filter noisy TLS handshake errors
	// from load balancer health checks
	if staticConfig.TLSCert.Get() != "" && staticConfig.TLSKey.Get() != "" {
		httpServer.ErrorLog = log.New(&tlsErrorFilterWriter{underlying: os.Stderr, logger: logger}, "", 0)
	}

	streamableHttpServer := mcpServer.ServeHTTP()
	mux.Handle(mcpEndpoint, streamableHttpServer)
	mux.HandleFunc(healthEndpoint, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/.well-known/", WellKnownHandler(cfgState, oauthState))

	metricsOnSeparatePort := staticConfig.MetricsPort.Get() != ""

	if !metricsOnSeparatePort {
		mux.HandleFunc(statsEndpoint, statsHandler(mcpServer))
		mux.Handle(metricsEndpoint, mcpServer.GetMetrics().PrometheusHandler())
	}

	metricsBindAddress := staticConfig.MetricsBindAddress.Get()
	if metricsBindAddress == "" {
		metricsBindAddress = staticConfig.BindAddress.Get()
	}

	var metricsServer *http.Server
	if metricsOnSeparatePort {
		metricsMux := http.NewServeMux()
		metricsMux.HandleFunc(healthEndpoint, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		metricsMux.HandleFunc(statsEndpoint, statsHandler(mcpServer))
		metricsMux.Handle(metricsEndpoint, mcpServer.GetMetrics().PrometheusHandler())
		metricsServer = &http.Server{
			Addr:              net.JoinHostPort(metricsBindAddress, staticConfig.MetricsPort.Get()),
			Handler:           metricsMux,
			ReadHeaderTimeout: staticConfig.HTTP.ReadHeaderTimeout.Get(),
			BaseContext:       func(_ net.Listener) context.Context { return ctx },
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Registering SIGHUP overrides Go's default disposition (terminate): os/signal
	// then drops it via a non-blocking send to this unread channel. Without a
	// config file cmd/root.go registers no reload handler, so this alone
	// preserves the documented "SIGHUP is ignored" behavior; with one, that
	// handler gets its own copy (Notify multicasts) and reloads.
	sigHupChan := make(chan os.Signal, 1)
	signal.Notify(sigHupChan, syscall.SIGHUP)
	defer signal.Stop(sigHupChan)

	listeningOnAllInterfaces := isAllInterfaces(staticConfig.BindAddress.Get())
	if listeningOnAllInterfaces && staticConfig.TLSCert.Get() == "" && !staticConfig.RequireOAuth.Get() {
		klogutil.LogWarn(logger,
			"HTTP server is listening on all interfaces without TLS or authentication, "+
				"consider setting bind_address to 127.0.0.1, enabling TLS, or enabling OAuth",
			klogutil.Field("bind_address", staticConfig.BindAddress.Get()),
		)
	}
	// The metrics server never uses TLS or OAuth, so the branch above is not
	// sufficient: TLS/OAuth on the main server would otherwise suppress the
	// warning while /metrics and /stats remain exposed on all interfaces.
	if metricsOnSeparatePort && isAllInterfaces(metricsBindAddress) {
		klogutil.LogWarn(logger,
			"Metrics server is listening on all interfaces without TLS or authentication, "+
				"exposing /metrics and /stats; TLS and OAuth on the main server do not apply. "+
				"Consider setting metrics_bind_address to 127.0.0.1 or restricting access with a network policy",
			klogutil.Field("metrics_bind_address", metricsBindAddress),
			klogutil.Field("metrics_port", staticConfig.MetricsPort.Get()),
		)
	}

	serverErr := make(chan error, 2)
	go func() {
		var err error
		endpoints := "/mcp, /healthz, /stats, /metrics"
		if metricsOnSeparatePort {
			endpoints = "/mcp, /healthz"
		}
		if staticConfig.TLSCert.Get() != "" && staticConfig.TLSKey.Get() != "" {
			logger.Info("HTTPS server starting",
				"server.addr", httpServer.Addr,
				"endpoints", endpoints,
			)
			err = httpServer.ListenAndServeTLS(staticConfig.TLSCert.Get(), staticConfig.TLSKey.Get())
		} else {
			logger.Info("HTTP server starting",
				"server.addr", httpServer.Addr,
				"endpoints", endpoints,
			)
			err = httpServer.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	if metricsServer != nil {
		go func() {
			logger.Info("Metrics server starting",
				"server.addr", metricsServer.Addr,
				"endpoints", "/metrics, /stats, /healthz",
			)
			if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				serverErr <- err
			}
		}()
	}

	var serveErr error
	select {
	case sig := <-sigChan:
		logger.Info("Received signal, initiating graceful shutdown", "signal", sig.String())
		cancel()
	case <-ctx.Done():
		logger.Info("Context cancelled, initiating graceful shutdown")
	case err := <-serverErr:
		logger.Error(err, "HTTP server error")
		serveErr = err
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	logger.Info("Shutting down HTTP server gracefully...")

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		// Don't fail Run() for errors during shutdown
		logger.Error(err, "HTTP server shutdown error")
	}

	if metricsServer != nil {
		if err := metricsServer.Shutdown(shutdownCtx); err != nil {
			logger.Error(err, "Metrics server shutdown error")
		}
	}

	// Always attempt MCP server shutdown (flushes metrics) even if HTTP shutdown failed
	if err := mcpServer.Shutdown(shutdownCtx); err != nil {
		// Don't fail Run() for errors during shutdown
		logger.Error(err, "MCP server shutdown error")
	}

	logger.Info("HTTP server shutdown complete")
	return serveErr
}
