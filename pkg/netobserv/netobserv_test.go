package netobserv

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/stretchr/testify/suite"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

type NetObservSuite struct {
	suite.Suite
	MockServer *test.MockServer
	Config     *config.Config
}

func (s *NetObservSuite) SetupTest() {
	s.MockServer = test.NewMockServer()
	s.MockServer.Config().BearerToken = ""
	s.Config = config.BaseDefault()
}

func (s *NetObservSuite) TearDownTest() {
	s.MockServer.Close()
}

func (s *NetObservSuite) mustNewClient() *NetObserv {
	client, err := NewNetObserv(context.Background(), s.Config, s.MockServer.Config(), nil)
	s.Require().NoError(err)
	return client
}

func (s *NetObservSuite) TestBackendLimitRequiresConfig() {
	_, err := (&NetObserv{}).backendLimit()
	s.ErrorIs(err, kubernetes.ErrBackendLimitUnavailable)
}

func (s *NetObservSuite) TestNewNetObserv_NilConfig() {
	client, err := NewNetObserv(context.Background(), nil, s.MockServer.Config(), nil)
	s.Nil(client)
	s.ErrorContains(err, "config is required")
}

func (s *NetObservSuite) TestNewNetObserv_NilRestConfig() {
	client, err := NewNetObserv(context.Background(), s.Config, nil, nil)
	s.Nil(client)
	s.ErrorContains(err, "kubernetes rest config is required")
}

func (s *NetObservSuite) TestNewNetObserv_SetsFields() {
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(`
		tls_min_version = "1.3"
		tls_cipher_suites = ["TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"]
		[toolset_configs.netobserv]
		url = "https://netobserv.example/"
		insecure = true
	`)))
	client := s.mustNewClient()

	s.Equal("https://netobserv.example/", client.target.URL())
	s.Equal("1.3", client.options.TLSMinVersion)
	s.Equal([]string{"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"}, client.options.TLSCipherSuites)
}

func (s *NetObservSuite) TestNewNetObserv_RejectsUntrustedDetectedNamespace() {
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(`
		[toolset_configs.netobserv]
		loki_mode = "LokiStack"
	`)))
	_, err := NewNetObserv(context.Background(), s.Config, s.MockServer.Config(), nil, EffectiveConfig{
		Found:     true,
		Namespace: "observability",
		Service:   "netobserv-console",
		Port:      9443,
	})
	s.ErrorContains(err, `namespace "observability" is not explicitly trusted`)
}

func (s *NetObservSuite) TestNewNetObserv_ExplicitEndpointFieldsWinOverDetection() {
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(`
		[toolset_configs.netobserv]
		namespace = "manual"
		service = "manual-service"
		port = 8080
	`)))
	client, err := NewNetObserv(context.Background(), s.Config, s.MockServer.Config(), nil, EffectiveConfig{
		Found:     true,
		Namespace: "detected",
		Service:   "detected-service",
		Port:      9443,
	})
	s.Require().NoError(err)
	s.Equal("https://manual-service.manual.svc.cluster.local:8080", client.target.URL())
}

func (s *NetObservSuite) TestExecuteGet() {
	var seenAuth string
	var seenPath string
	var seenQuery url.Values
	s.MockServer.Config().BearerToken = "token-xyz"
	s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPath = r.URL.Path
		seenQuery = r.URL.Query()
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		[toolset_configs.netobserv]
		url = "%s"
		insecure = true
	`, s.MockServer.Config().Host))))
	client := s.mustNewClient()

	content, err := client.ExecuteGet(s.T().Context(), "/api/loki/flow/records", map[string]any{
		"namespace": "default",
		"timeRange": 300,
		"limit":     50,
	})
	s.Require().NoError(err)
	s.Equal(`{"status":"ok"}`, content)
	s.Equal("Bearer token-xyz", seenAuth)
	s.Equal("/api/loki/flow/records", seenPath)
	s.Equal("default", seenQuery.Get("namespace"))
	s.NotEmpty(seenQuery.Get("startTime"))
	s.NotEmpty(seenQuery.Get("endTime"))
	s.Empty(seenQuery.Get("timeRange"))
	s.Equal("50", seenQuery.Get("limit"))

	s.Run("reads bearer token from BearerTokenFile", func() {
		tokenFile := filepath.Join(s.T().TempDir(), "token")
		s.Require().NoError(os.WriteFile(tokenFile, []byte("file-sa-token\n"), 0600))
		s.MockServer.ResetHandlers()
		s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.Equal("Bearer file-sa-token", r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		s.MockServer.Config().BearerToken = ""
		s.MockServer.Config().BearerTokenFile = tokenFile
		client := s.mustNewClient()

		content, err := client.ExecuteGet(s.T().Context(), "/api/loki/flow/records", nil)
		s.Require().NoError(err)
		s.Equal(`{"status":"ok"}`, content)
	})

	s.Run("returns error when JSON response exceeds maximum allowed size", func() {
		s.Config.MaxBackendResponseBytes.SetForTest(8)
		s.MockServer.ResetHandlers()
		s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", 9)))
		}))
		_, err := client.ExecuteGet(s.T().Context(), "/api/loki/flow/records", nil)
		var tooLarge *kubernetes.BackendResponseTooLargeError
		s.Require().ErrorAs(err, &tooLarge)
		s.Equal(int64(8), tooLarge.Limit)
	})
}

func (s *NetObservSuite) TestExecuteGetIgnoresEndpointFragments() {
	s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.RequestURI))
	}))
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		[toolset_configs.netobserv]
		url = "%s/base"
		insecure = true
	`, s.MockServer.Config().Host))))
	client := s.mustNewClient()

	for _, path := range []string{"/api/test", "/api/test%23literal"} {
		s.Run(path, func() {
			body, err := client.ExecuteGet(s.T().Context(), path+"#ignored", map[string]any{"namespace": "value#literal"})
			s.Require().NoError(err)
			received, err := url.ParseRequestURI(body)
			s.Require().NoError(err)
			s.Equal("/base"+path, received.EscapedPath())
			s.Equal("value#literal", received.Query().Get("namespace"))
		})
	}
}

func (s *NetObservSuite) TestExecuteGetAccept_csv() {
	var seenAccept string
	s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAccept = r.Header.Get("Accept")
		_, _ = w.Write([]byte("col1,col2\na,b"))
	}))
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		[toolset_configs.netobserv]
		url = "%s"
		insecure = true
	`, s.MockServer.Config().Host))))
	client := s.mustNewClient()

	response, err := client.ExecuteGetAccept(s.T().Context(), "/api/loki/export", map[string]any{
		"format": "csv",
	}, "text/csv,*/*")
	s.Require().NoError(err)
	s.Equal("col1,col2\na,b", response.Body)
	s.Equal("text/csv,*/*", seenAccept)
}

func (s *NetObservSuite) TestExecuteGetAccept_overCap() {
	s.MockServer.ResetHandlers()
	s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 32)))
	}))
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		max_backend_response_bytes = 16
		[toolset_configs.netobserv]
		url = "%s"
		insecure = true
	`, s.MockServer.Config().Host))))
	client := s.mustNewClient()

	response, err := client.ExecuteGetAccept(s.T().Context(), "/api/loki/export", nil, "text/csv,*/*")
	s.Require().NoError(err)
	s.Equal(strings.Repeat("x", 16)+kubernetes.BackendTruncationNotice, response.Body)
}

func (s *NetObservSuite) TestNewNetObserv_usesSafeDefaultURLWithoutDiscovery() {
	client := s.mustNewClient()
	s.Equal(DefaultPluginURL(true), client.target.URL())
}

func (s *NetObservSuite) TestRequireTLS_ConfigValidation() {
	s.Run("rejects HTTP URL when require_tls is enabled", func() {
		_, err := config.ReadToml(s.T().Context(), []byte(`
			require_tls = true
			[toolset_configs.netobserv]
			url = "http://netobserv.example/"
			insecure = true
		`))
		s.Require().Error(err)
		s.ErrorContains(err, "require_tls is enabled but NetObserv URL uses \"http\" scheme")
	})

	s.Run("accepts HTTPS URL when require_tls is enabled", func() {
		tempDir := s.T().TempDir()
		caFile := filepath.Join(tempDir, "ca.crt")
		s.Require().NoError(os.WriteFile(caFile, []byte("test ca content"), 0644))
		cfg, err := config.ReadToml(s.T().Context(), []byte(`
			require_tls = true
			[toolset_configs.netobserv]
			url = "https://netobserv.example/"
			insecure = false
			certificate_authority = "`+filepath.ToSlash(caFile)+`"
		`))
		s.Require().NoError(err)
		s.NotNil(cfg)
	})

	s.Run("rejects require_tls change on reload", func() {
		tempDir := s.T().TempDir()
		caFile := filepath.Join(tempDir, "ca.crt")
		s.Require().NoError(os.WriteFile(caFile, []byte("test ca content"), 0644))
		caFileForTOML := filepath.ToSlash(caFile)
		prev, err := config.ReadToml(s.T().Context(), []byte(`
			require_tls = true
			[toolset_configs.netobserv]
			url = "https://netobserv.example/"
			certificate_authority = "`+caFileForTOML+`"
		`))
		s.Require().NoError(err)
		_, err = config.ReadToml(s.T().Context(), []byte(`
			require_tls = false
			[toolset_configs.netobserv]
			url = "https://netobserv.example/"
			insecure = true
			certificate_authority = "`+caFileForTOML+`"
		`), config.WithPrevious(prev))
		s.Require().Error(err)
		s.ErrorContains(err, "non-reloadable option require_tls changed")
	})

	s.Run("Validate rejects insecure netobserv after require_tls is enabled", func() {
		cfg, err := config.ReadToml(s.T().Context(), []byte(`
			[toolset_configs.netobserv]
			url = "https://netobserv.example/"
			insecure = true
		`))
		s.Require().NoError(err)
		cfg.RequireTLS.SetForTest(true)
		err = cfg.ValidateRequireTLS()
		s.Require().Error(err)
		s.ErrorContains(err, "insecure=true disables certificate verification")
	})
}

func (s *NetObservSuite) TestCreateHTTPClient_failsClosedOnInvalidCA() {
	client := s.mustNewClient()
	client.options.CAFiles = []string{filepath.Join(s.T().TempDir(), "missing-ca.crt")}

	_, err := client.createHTTPClient(s.T().Context())
	s.Require().Error(err)
	s.ErrorContains(err, "read CA file")
}

func (s *NetObservSuite) TestExecuteGet_rejectsRedirects() {
	redirectTarget := test.NewMockServer()
	redirectTarget.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Fail("redirect target should not be called")
	}))
	s.T().Cleanup(redirectTarget.Close)

	s.MockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.Config().Host+"/stolen", http.StatusFound)
	}))
	s.Config = test.Must(config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		[toolset_configs.netobserv]
		url = "%s"
		insecure = true
	`, s.MockServer.Config().Host))))
	client := s.mustNewClient()

	_, err := client.ExecuteGet(s.T().Context(), "/api/loki/flow/records", nil)
	s.Require().Error(err)
	s.ErrorContains(err, "redirects are not allowed")
}

func (s *NetObservSuite) TestSynthesizedURLMatchesClientTransport() {
	for _, tc := range []struct {
		name        string
		isOpenShift bool
		insecure    bool
		scheme      string
	}{
		{name: "Kubernetes defaults to HTTPS", scheme: "https"},
		{name: "Kubernetes permits HTTP explicitly", insecure: true, scheme: "http"},
		{name: "OpenShift defaults to HTTPS", isOpenShift: true, scheme: "https"},
		{name: "OpenShift keeps HTTPS with insecure", isOpenShift: true, insecure: true, scheme: "https"},
	} {
		s.Run(tc.name, func() {
			var handler http.Handler = http.NotFoundHandler()
			if tc.isOpenShift {
				handler = test.NewInOpenShiftHandler()
			}
			apiServer := httptest.NewServer(handler)
			defer apiServer.Close()
			dc, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: apiServer.URL})
			s.Require().NoError(err)
			cfg, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
				[toolset_configs.netobserv]
				insecure = %t
			`, tc.insecure)), config.WithBaseDefault())
			s.Require().NoError(err)
			client, err := NewNetObserv(s.T().Context(), cfg, &rest.Config{}, dc)
			s.Require().NoError(err)
			want := tc.scheme + "://netobserv-plugin.netobserv.svc.cluster.local:9001"
			s.Equal(want, client.target.URL())
			ext, ok := cfg.GetToolsetConfig(ToolsetConfigKey)
			s.Require().True(ok)
			s.Equal(want, ext.(*Config).ResolvedURL(tc.isOpenShift))
			if !tc.insecure {
				s.Equal(want, DefaultPluginURL(tc.isOpenShift))
			}
		})
	}
}

func (s *NetObservSuite) TestNewNetObserv_openShiftTargetUsesHTTPSURL() {
	srv := httptest.NewServer(test.NewInOpenShiftHandler())
	s.T().Cleanup(srv.Close)
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: srv.URL})
	s.Require().NoError(err)

	client, err := NewNetObserv(context.Background(), s.Config, s.MockServer.Config(), discoveryClient)
	s.Require().NoError(err)
	s.Equal(DefaultPluginURL(true), client.target.URL())
}

func (s *NetObservSuite) TestCreateHTTPClient_pinsProvidedCA() {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	s.T().Cleanup(srv.Close)
	pinnedCA := filepath.Join(s.T().TempDir(), "pinned-ca.crt")
	s.Require().NoError(os.WriteFile(pinnedCA,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))

	newClient := func(caFile string) *NetObserv {
		cfg, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
			[toolset_configs.netobserv]
			url = %q
			certificate_authority = %q
		`, srv.URL, filepath.ToSlash(caFile))), config.WithBaseDefault())
		s.Require().NoError(err)
		client, err := NewNetObserv(s.T().Context(), cfg, &rest.Config{}, nil)
		s.Require().NoError(err)
		return client
	}
	s.Run("verifies against the pinned CA", func() {
		client := newClient(pinnedCA)

		_, err := client.ExecuteGet(s.T().Context(), "/api/loki/flow/records", nil)
		s.NoError(err)
	})

	s.Run("rejects a server cert not signed by the pinned CA", func() {
		client := newClient(s.writeSelfSignedCA())

		_, err := client.ExecuteGet(s.T().Context(), "/api/loki/flow/records", nil)
		s.Error(err)
	})
}

// writeSelfSignedCA generates a self-signed CA certificate unrelated to the httptest server cert,
// writes it to a temp file, and returns the path.
func (s *NetObservSuite) writeSelfSignedCA() string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s.Require().NoError(err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "unrelated-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	s.Require().NoError(err)
	path := filepath.Join(s.T().TempDir(), "unrelated-ca.crt")
	s.Require().NoError(os.WriteFile(path,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	return path
}

func TestNetObserv(t *testing.T) {
	suite.Run(t, new(NetObservSuite))
}
