package kiali_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/kiali"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/stretchr/testify/suite"
	"k8s.io/client-go/rest"
)

type BackendSuite struct {
	suite.Suite
}

func TestBackend(t *testing.T) {
	suite.Run(t, new(BackendSuite))
}

func (s *BackendSuite) config(address string, insecure bool, caFile string) *config.Config {
	cfg, err := config.ReadToml(s.T().Context(), []byte(fmt.Sprintf(`
		require_tls = false
		[toolset_configs.kiali]
		url = %q
		insecure = %t
		certificate_authority = %q
	`, address, insecure, filepath.ToSlash(caFile))))
	s.Require().NoError(err)
	return cfg
}

func (s *BackendSuite) TestTransportSettings() {
	for _, test := range []struct {
		name       string
		insecure   bool
		requireTLS bool
		allowed    bool
	}{
		{name: "HTTP needs explicit permission"},
		{name: "explicit insecure HTTP", insecure: true, allowed: true},
		{name: "TLS required", requireTLS: true},
		{name: "conflicting settings", insecure: true, requireTLS: true},
	} {
		s.Run(test.name, func() {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte(`{"status":{"Kiali state":"running"}}`))
			}))
			defer server.Close()

			cfg := s.config(server.URL, test.insecure, "")
			cfg.RequireTLS.SetForTest(test.requireTLS)
			client, err := kiali.NewKiali(s.T().Context(), cfg, &rest.Config{BearerToken: "selected"})
			if !test.allowed {
				s.Error(err)
				s.Zero(requests.Load())
				return
			}

			s.Require().NoError(err)
			s.True(client.Available(s.T().Context()))
			_, err = client.ExecuteRequest(s.T().Context(), "/api/test", nil)
			s.NoError(err)
			s.Equal(int32(2), requests.Load())
		})
	}
}

func (s *BackendSuite) TestVerifiedTLSUsesDerivedCredential() {
	var matched atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer exchanged" {
			matched.Add(1)
		}
		_, _ = w.Write([]byte(`{"status":{"Kiali state":"running"}}`))
	}))
	defer server.Close()

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	file := filepath.Join(s.T().TempDir(), "ca.pem")
	s.Require().NoError(os.WriteFile(file, ca, 0o600))
	cfg := s.config(server.URL, false, file)
	cfg.RequireTLS.SetForTest(true)
	client, err := kiali.NewKiali(s.T().Context(), cfg, &rest.Config{BearerToken: "exchanged"})
	s.Require().NoError(err)
	ctx := context.WithValue(s.T().Context(), kubernetes.OAuthAuthorizationHeader, "Bearer incoming")

	s.True(client.Available(ctx))
	_, err = client.ExecuteRequest(ctx, "/api/test", nil)
	s.NoError(err)
	s.Equal(int32(2), matched.Load())
}

func (s *BackendSuite) TestEndpointFragmentsAreIgnored() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.RequestURI))
	}))
	defer server.Close()
	client, err := kiali.NewKiali(s.T().Context(), s.config(server.URL+"/base", true, ""), &rest.Config{})
	s.Require().NoError(err)

	for _, path := range []string{"/api/test", "/api/test%23literal"} {
		s.Run(path, func() {
			body, err := client.ExecuteRequest(s.T().Context(), path+"?filter=value%23literal#ignored", nil)
			s.Require().NoError(err)
			s.Equal("/base"+path+"?filter=value%23literal", body)
		})
	}
}

func (s *BackendSuite) TestBothRequestPathsRejectRedirects() {
	var received atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/api/status", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := kiali.NewKiali(s.T().Context(), s.config(server.URL, true, ""), &rest.Config{BearerToken: "selected"})
	s.Require().NoError(err)

	s.False(client.Available(s.T().Context()))
	_, err = client.ExecuteRequest(s.T().Context(), "/api/test", nil)
	s.ErrorContains(err, "redirects are not allowed")
	s.Zero(received.Load())
}

func (s *BackendSuite) TestInvalidCAFailsClosed() {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	file := filepath.Join(s.T().TempDir(), "ca.pem")
	s.Require().NoError(os.WriteFile(file, []byte("invalid CA"), 0o600))
	client, err := kiali.NewKiali(s.T().Context(), s.config(server.URL, false, file), &rest.Config{BearerToken: "selected"})
	s.Require().NoError(err)

	s.False(client.Available(s.T().Context()))
	_, err = client.ExecuteRequest(s.T().Context(), "/api/test", nil)
	s.ErrorContains(err, "invalid CA")
	s.Zero(requests.Load())
}
