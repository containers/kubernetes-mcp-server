package kiali

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

func kialiTestConfig(url string) *config.Config {
	cfg, err := config.ReadToml(context.Background(), []byte(fmt.Sprintf(`
		[toolset_configs.kiali]
		url = "%s"
	`, url)))
	if err != nil {
		panic(err)
	}
	return cfg
}

func testKialiClient(t *testing.T, cfg *config.Config) *Kiali {
	k, err := NewKiali(cfg, &rest.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestKialiForStatusProbe_HonorsRequireTLS(t *testing.T) {
	t.Run("blocks HTTP when require_tls is enabled", func(t *testing.T) {
		var hit atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hit.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"Kiali state": "running"},
			})
		}))
		defer srv.Close()

		cfg := config.New()
		cfg.RequireTLS.SetForTest(true)
		if probeStatusURL(context.Background(), srv.URL, &Config{Url: srv.URL}, cfg, "secret-token", false) {
			t.Fatal("expected probe to fail when require_tls blocks HTTP")
		}
		if hit.Load() {
			t.Fatal("HTTP mock must not be reached when require_tls is enabled")
		}
	})

	t.Run("allows HTTP when require_tls is disabled", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer secret-token" {
				t.Errorf("unexpected Authorization header: %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"Kiali state": "running"},
			})
		}))
		defer srv.Close()

		cfg := config.New()
		cfg.RequireTLS.SetForTest(false)
		if !probeStatusURL(context.Background(), srv.URL, &Config{Url: srv.URL}, cfg, "secret-token", false) {
			t.Fatal("expected probe to succeed when require_tls is disabled")
		}
	})
}

func TestKiali_Available(t *testing.T) {
	t.Run("returns true for valid status payload", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/status" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"Kiali state": "running"},
			})
		}))
		defer srv.Close()

		k := testKialiClient(t, kialiTestConfig(srv.URL))
		if !k.Available(context.Background()) {
			t.Fatal("expected probe to succeed")
		}
	})

	t.Run("respects the configured backend response limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":{"Kiali state":"running"}}`))
		}))
		defer srv.Close()

		cfg := kialiTestConfig(srv.URL)
		cfg.MaxBackendResponseBytes.SetForTest(8)
		k := testKialiClient(t, cfg)
		if k.Available(context.Background()) {
			t.Fatal("expected probe to reject a response exceeding the configured limit")
		}
	})

	t.Run("returns false for missing status object", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"externalServices":[]}`))
		}))
		defer srv.Close()
		k := testKialiClient(t, kialiTestConfig(srv.URL))
		if k.Available(context.Background()) {
			t.Fatal("expected probe to fail")
		}
	})

	t.Run("returns false on connection error", func(t *testing.T) {
		k := testKialiClient(t, kialiTestConfig("http://127.0.0.1:1"))
		if k.Available(context.Background()) {
			t.Fatal("expected probe to fail for unreachable URL")
		}
	})

	t.Run("returns false on probe timeout", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()

		go func() {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			time.Sleep(2 * time.Second)
			_ = conn.Close()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		k := testKialiClient(t, kialiTestConfig("http://"+listener.Addr().String()))
		if k.Available(ctx) {
			t.Fatal("expected probe to fail on timeout")
		}
	})

	t.Run("returns false when URL is not configured", func(t *testing.T) {
		k := testKialiClient(t, config.New())
		if k.Available(context.Background()) {
			t.Fatal("expected unavailable without configured URL")
		}
	})

	t.Run("returns true on temporary DNS error to fail open", func(t *testing.T) {
		if !isTemporaryDNSProbeError(&net.DNSError{IsTemporary: true}) {
			t.Fatal("expected temporary DNS error to fail open")
		}
		if isTemporaryDNSProbeError(context.DeadlineExceeded) {
			t.Fatal("expected timeout not to fail open")
		}
	})
}

func TestProbeStatusURL_TemporaryDNSFailure(t *testing.T) {
	// Swap in a resolver whose dial always fails with a timeout so lookups
	// fail with a temporary DNS error, then restore it.
	orig := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, context.DeadlineExceeded
		},
	}
	t.Cleanup(func() { net.DefaultResolver = orig })

	const candidateURL = "http://kiali.istio-system.svc:20001"

	t.Run("discovery probe fails closed", func(t *testing.T) {
		if probeStatusURL(context.Background(), candidateURL, nil, nil, "", false) {
			t.Fatal("expected discovery probe to reject candidate on temporary DNS failure")
		}
	})

	t.Run("configured availability check fails open", func(t *testing.T) {
		if !probeStatusURL(context.Background(), candidateURL, nil, nil, "", true) {
			t.Fatal("expected availability check to fail open on temporary DNS failure")
		}
	})
}
