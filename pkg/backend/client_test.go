package backend_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/suite"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
)

type ClientSuite struct {
	suite.Suite
}

func TestClient(t *testing.T) {
	suite.Run(t, new(ClientSuite))
}

func (s *ClientSuite) server(handler http.HandlerFunc) *httptest.Server {
	server := httptest.NewTLSServer(handler)
	s.T().Cleanup(server.Close)
	return server
}

func certificatePEM(server *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}

func (s *ClientSuite) client(server *httptest.Server, basePath, token string) *http.Client {
	baseURL := server.URL + basePath
	target, err := (backend.Policy{URL: baseURL}).Resolve(s.T().Context(), &backend.URLRef{URL: baseURL})
	s.Require().NoError(err)

	client, err := backend.NewClient(target, token, backend.Options{CAData: certificatePEM(server), Timeout: 5 * time.Second})
	s.Require().NoError(err)
	s.T().Cleanup(client.CloseIdleConnections)
	return client
}

func echoAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Received-Authorization", strings.Join(r.Header.Values("Authorization"), ","))
	w.WriteHeader(http.StatusNoContent)
}

func (s *ClientSuite) TestExistingCredentialSelection() {
	server := s.server(echoAuthorization)
	ctx := context.WithValue(s.T().Context(), kubernetes.OAuthAuthorizationHeader, "Bearer incoming")
	derived := &rest.Config{BearerToken: "exchanged"}

	for _, test := range []struct {
		name     string
		mode     auth.AuthMode
		expected string
	}{
		{name: "derived REST config retains exchanged token", mode: auth.AuthModeKubeConfig, expected: "Bearer exchanged"},
		{name: "header selection retains incoming token", mode: auth.AuthModeHeader, expected: "Bearer incoming"},
	} {
		s.Run(test.name, func() {
			selected, err := auth.ReadToken(ctx, derived, test.mode)
			s.Require().NoError(err)
			client := s.client(server, "/api", selected)

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/status", nil)
			s.Require().NoError(err)
			resp, err := client.Do(req)
			s.Require().NoError(err)
			s.Require().NoError(resp.Body.Close())
			s.Equal(test.expected, resp.Header.Get("Received-Authorization"))
		})
	}
}

func (s *ClientSuite) TestSelectedTokenReplacesRequestHeaders() {
	server := s.server(echoAuthorization)
	client := s.client(server, "/api", "selected")
	req, err := http.NewRequestWithContext(s.T().Context(), http.MethodGet, server.URL+"/api/status", nil)
	s.Require().NoError(err)
	req.Header["Authorization"] = []string{"Bearer old"}
	req.Header["authorization"] = []string{"Bearer other"}

	resp, err := client.Do(req)
	s.Require().NoError(err)
	s.Require().NoError(resp.Body.Close())
	s.Equal("Bearer selected", resp.Header.Get("Received-Authorization"))
	s.Equal([]string{"Bearer old"}, req.Header["Authorization"])
	//nolint:staticcheck // Verify the original noncanonical header key is preserved.
	s.Equal([]string{"Bearer other"}, req.Header["authorization"])
}

func (s *ClientSuite) TestEmptySelectedToken() {
	server := s.server(echoAuthorization)
	client := s.client(server, "/api", "")
	req, err := http.NewRequestWithContext(s.T().Context(), http.MethodGet, server.URL+"/api/status", nil)
	s.Require().NoError(err)
	req.Header.Set("Authorization", "Bearer unselected")

	resp, err := client.Do(req)
	s.Require().NoError(err)
	s.Require().NoError(resp.Body.Close())
	s.Empty(resp.Header.Get("Received-Authorization"))
}

func (s *ClientSuite) TestRejectsRequestsOutsideTarget() {
	var requests atomic.Int32
	server := s.server(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1) })
	other := s.server(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1) })
	client := s.client(server, "/api", "selected")

	for _, address := range []string{
		other.URL + "/api/status",
		strings.Replace(server.URL, "127.0.0.1", "localhost", 1) + "/api/status",
		strings.Replace(server.URL, "https://", "http://", 1) + "/api/status",
		server.URL + "/other",
		server.URL + "/api-other",
		server.URL + "/api/../other",
		server.URL + "/api/%2e%2e/other",
		server.URL + "/api/%252e%252e/other",
		server.URL + "/api/%2f../other",
		server.URL + "/api/%5c../other",
		server.URL + "/api//../other",
		server.URL + "/api/status#fragment",
	} {
		s.Run(address, func() {
			req, err := http.NewRequestWithContext(s.T().Context(), http.MethodGet, address, nil)
			s.Require().NoError(err)
			_, err = client.Do(req)
			s.Error(err)
		})
	}

	s.Run("Host override", func() {
		req, err := http.NewRequestWithContext(s.T().Context(), http.MethodGet, server.URL+"/api/status", nil)
		s.Require().NoError(err)
		req.Host = "attacker.example"
		_, err = client.Do(req)
		s.ErrorContains(err, "Host")
	})

	s.Run("URL credentials", func() {
		req, err := http.NewRequestWithContext(s.T().Context(), http.MethodGet, server.URL+"/api/status", nil)
		s.Require().NoError(err)
		req.URL.User = url.UserPassword("user", "password")
		_, err = client.Do(req)
		s.ErrorContains(err, "authorized origin")
	})

	s.Zero(requests.Load(), "rejected requests must not reach either backend")
}

func (s *ClientSuite) TestRedirects() {
	for _, status := range []int{301, 302, 303, 307, 308} {
		s.Run(fmt.Sprint(status), func() {
			var received atomic.Int32
			other := s.server(func(w http.ResponseWriter, _ *http.Request) { received.Add(1) })
			server := s.server(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+"/api", status)
			})
			client := s.client(server, "/api", "selected")

			for _, caller := range []*http.Client{
				client,
				{Transport: client.Transport, Timeout: 5 * time.Second},
			} {
				req, err := http.NewRequestWithContext(s.T().Context(), http.MethodPost, server.URL+"/api", strings.NewReader("payload"))
				s.Require().NoError(err)
				resp, err := caller.Do(req)
				if resp != nil {
					s.Require().NoError(resp.Body.Close())
				}
				s.Error(err)
			}

			s.Zero(received.Load(), "SDK redirects must not send credentials to another origin")
		})
	}

	s.Run("same-origin redirect", func() {
		var requests atomic.Int32
		server := s.server(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.Redirect(w, r, "/api/other", http.StatusFound)
		})
		client := s.client(server, "/api", "selected")
		resp, err := client.Get(server.URL + "/api")
		if resp != nil {
			s.Require().NoError(resp.Body.Close())
		}
		s.ErrorContains(err, "redirects are not allowed")
		s.Equal(int32(1), requests.Load())
	})
}

func (s *ClientSuite) TestConcurrentCallerIsolation() {
	server := s.server(echoAuthorization)
	first := s.client(server, "/api", "first")
	second := s.client(server, "/api", "second")
	req, err := http.NewRequestWithContext(s.T().Context(), http.MethodGet, server.URL+"/api/status", nil)
	s.Require().NoError(err)

	results := make(chan error, 12)
	for range 6 {
		for client, expected := range map[*http.Client]string{first: "Bearer first", second: "Bearer second"} {
			go func() {
				resp, err := client.Do(req)
				if err == nil {
					err = resp.Body.Close()
					if got := resp.Header.Get("Received-Authorization"); got != expected {
						err = fmt.Errorf("unexpected caller credential: %q", got)
					}
				}
				results <- err
			}()
		}
	}

	for range 12 {
		s.NoError(<-results)
	}
	s.Empty(req.Header.Get("Authorization"))
}

func (s *ClientSuite) TestCertificateVerification() {
	var requests atomic.Int32
	server := s.server(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1) })
	target, err := (backend.Policy{URL: server.URL}).Resolve(s.T().Context(), &backend.URLRef{URL: server.URL})
	s.Require().NoError(err)

	client, err := backend.NewClient(target, "selected", backend.Options{})
	s.Require().NoError(err)
	s.T().Cleanup(client.CloseIdleConnections)
	_, err = client.Get(server.URL)
	s.Error(err)
	s.Zero(requests.Load())
}

func (s *ClientSuite) TestCAFile() {
	server := s.server(echoAuthorization)
	file := filepath.Join(s.T().TempDir(), "ca.pem")
	s.Require().NoError(os.WriteFile(file, certificatePEM(server), 0o600))
	target, err := (backend.Policy{URL: server.URL}).Resolve(s.T().Context(), &backend.URLRef{URL: server.URL})
	s.Require().NoError(err)

	client, err := backend.NewClient(target, "selected", backend.Options{CAFiles: []string{file}})
	s.Require().NoError(err)
	s.T().Cleanup(client.CloseIdleConnections)
	resp, err := client.Get(server.URL)
	s.Require().NoError(err)
	s.Require().NoError(resp.Body.Close())
	s.Equal("Bearer selected", resp.Header.Get("Received-Authorization"))
}

func (s *ClientSuite) TestInvalidClientOptions() {
	target, err := (backend.Policy{URL: "https://backend.example"}).Resolve(s.T().Context(), &backend.URLRef{URL: "https://backend.example"})
	s.Require().NoError(err)

	for _, options := range []backend.Options{
		{CAData: []byte("invalid PEM")},
		{CAFiles: []string{filepath.Join(s.T().TempDir(), "missing.pem")}},
		{TLSMinVersion: "invalid"},
		{TLSCipherSuites: []string{"invalid"}},
		{Timeout: -time.Second},
	} {
		s.Run("invalid transport options", func() {
			_, err := backend.NewClient(target, "selected", options)
			s.Error(err)
		})
	}

	s.Run("zero target", func() {
		_, err := backend.NewClient(backend.Target{}, "selected", backend.Options{})
		s.ErrorContains(err, "authorized backend target")
	})

	s.Run("invalid token is redacted", func() {
		_, err := backend.NewClient(target, "secret\r\nInjected: value", backend.Options{})
		s.Require().Error(err)
		s.NotContains(err.Error(), "secret")
	})
}

func (s *ClientSuite) TestRejectedRequestClosesBody() {
	server := s.server(echoAuthorization)
	client := s.client(server, "/api", "selected")
	file, err := os.CreateTemp(s.T().TempDir(), "body")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = file.Close() })
	req, err := http.NewRequestWithContext(s.T().Context(), http.MethodPost, server.URL+"/other", file)
	s.Require().NoError(err)

	_, err = client.Transport.RoundTrip(req)
	s.Require().Error(err)
	_, err = io.ReadAll(file)
	s.ErrorIs(err, os.ErrClosed)
}

func (s *ClientSuite) TestExplicitInsecurePolicy() {
	for _, scheme := range []string{"http", "https"} {
		s.Run(scheme, func() {
			var server *httptest.Server
			if scheme == "http" {
				server = httptest.NewServer(http.HandlerFunc(echoAuthorization))
			} else {
				server = httptest.NewTLSServer(http.HandlerFunc(echoAuthorization))
			}
			defer server.Close()

			target, err := (backend.Policy{URL: server.URL, AllowInsecure: true}).Resolve(s.T().Context(), &backend.URLRef{URL: server.URL})
			s.Require().NoError(err)
			client, err := backend.NewClient(target, "selected", backend.Options{})
			s.Require().NoError(err)
			defer client.CloseIdleConnections()

			var logs strings.Builder
			logger := funcr.New(func(_, line string) { logs.WriteString(line) }, funcr.Options{})
			ctx := klog.NewContext(s.T().Context(), logger)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
			s.Require().NoError(err)
			resp, err := client.Do(req)
			s.Require().NoError(err)
			s.Require().NoError(resp.Body.Close())
			s.Equal("Bearer selected", resp.Header.Get("Received-Authorization"))
			s.Contains(logs.String(), "insecure transport")
			s.NotContains(logs.String(), "selected")
		})
	}
}
