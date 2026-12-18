package backend_test

import (
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/stretchr/testify/suite"
)

type TargetSuite struct {
	suite.Suite
}

func TestTarget(t *testing.T) {
	suite.Run(t, new(TargetSuite))
}

func (s *TargetSuite) TestConfiguredURL() {
	policy := backend.Policy{URL: "https://backend.example/api"}

	for _, candidate := range []string{
		"https://backend.example/api",
		"https://BACKEND.example:443/api/",
	} {
		s.Run(candidate, func() {
			target, err := policy.Resolve(s.T().Context(), &backend.URLRef{URL: candidate})
			s.Require().NoError(err)
			s.Equal(policy.URL, target.URL())
		})
	}
}

func (s *TargetSuite) TestConfiguredURLRejectsDifferentRecipients() {
	policy := backend.Policy{
		URL:               "https://backend.example/api",
		AllowedNamespaces: []string{"monitoring"},
	}

	for _, candidate := range []string{
		"https://attacker.example/api",
		"https://backend.example.attacker.example/api",
		"https://backend.example:8443/api",
		"https://backend.example/other",
		"https://backend.example/api/child",
		"https://loki.monitoring.svc.cluster.local:8080/api",
	} {
		s.Run(candidate, func() {
			_, err := policy.Resolve(s.T().Context(), &backend.URLRef{URL: candidate})
			s.ErrorContains(err, "does not match")
		})
	}

	s.Run("explicit URL takes precedence over namespace policy", func() {
		_, err := policy.Resolve(s.T().Context(), &backend.ServiceRef{Name: "loki", Namespace: "monitoring", Port: 8080})
		s.ErrorContains(err, "explicitly configured URL")
	})
}

func (s *TargetSuite) TestRejectsInvalidURLs() {
	for _, candidate := range []string{
		"",
		"http://backend.example/api",
		"//backend.example/api",
		"https://user:secret@backend.example/api",
		"https://backend.example/api?token=secret",
		"https://backend.example/api?",
		"https://backend.example/api#fragment",
		"https://backend.example/api#",
		"https://backend.example:/api",
		"https://backend.example:65536/api",
		"https://backend.example:0/api",
		"https://backend.example:invalid/api",
		"https://backend.example/api/../other",
		"https://backend.example/api/%2e%2e/other",
		"https://backend.example/api/%252e%252e/other",
		"https://backend.example/api/%5cother",
		"https://backend.example/api//other",
	} {
		s.Run(candidate, func() {
			_, err := (backend.Policy{URL: candidate}).Resolve(s.T().Context(), &backend.URLRef{URL: candidate})
			s.Error(err)
		})
	}

	s.Run("URL needs operator policy", func() {
		_, err := (backend.Policy{}).Resolve(s.T().Context(), &backend.URLRef{URL: "https://backend.example/api"})
		s.ErrorContains(err, "explicitly configured URL policy")
	})

	s.Run("parse errors redact credentials", func() {
		_, err := (backend.Policy{URL: "https://backend.example"}).Resolve(s.T().Context(), &backend.URLRef{URL: "https://user:secret@backend.example:invalid"})
		s.Require().Error(err)
		s.NotContains(err.Error(), "secret")
	})
}

func (s *TargetSuite) TestDiscoveredService() {
	service := backend.ServiceRef{Name: "loki", Namespace: "monitoring", Port: 8080, BasePath: "/api/logs/v1"}

	s.Run("standard cluster domain", func() {
		target, err := (backend.Policy{AllowedNamespaces: []string{"monitoring"}}).Resolve(s.T().Context(), &service)
		s.Require().NoError(err)
		s.Equal("https://loki.monitoring.svc.cluster.local:8080/api/logs/v1", target.URL())
	})

	s.Run("custom cluster domain", func() {
		target, err := (backend.Policy{AllowedNamespaces: []string{"monitoring"}, ClusterDomain: "cluster.example"}).Resolve(s.T().Context(), &service)
		s.Require().NoError(err)
		s.Equal("https://loki.monitoring.svc.cluster.example:8080/api/logs/v1", target.URL())
	})

	for _, namespaces := range [][]string{nil, {}, {"other"}, {"*", "other"}} {
		s.Run("requires explicitly trusted namespace", func() {
			_, err := (backend.Policy{AllowedNamespaces: namespaces}).Resolve(s.T().Context(), &service)
			s.ErrorContains(err, "not explicitly trusted")
		})
	}
	for _, wildcard := range []string{"*", "**"} {
		s.Run("explicit wildcard "+wildcard, func() {
			target, err := (backend.Policy{AllowedNamespaces: []string{wildcard}}).Resolve(s.T().Context(), &service)
			s.Require().NoError(err)
			s.Equal("https://loki.monitoring.svc.cluster.local:8080/api/logs/v1", target.URL())
		})
	}

	s.Run("authorizes destination namespace", func() {
		redirected := service
		redirected.Namespace = "attacker"
		_, err := (backend.Policy{AllowedNamespaces: []string{"monitoring"}}).Resolve(s.T().Context(), &redirected)
		s.ErrorContains(err, "not explicitly trusted")
	})
}

func (s *TargetSuite) TestRejectsInvalidServiceReferences() {
	policy := backend.Policy{AllowedNamespaces: []string{"monitoring"}}

	for _, service := range []backend.ServiceRef{
		{Name: "loki@attacker.example", Namespace: "monitoring", Port: 8080},
		{Name: "loki", Namespace: "monitoring/attacker", Port: 8080},
		{Name: "loki", Namespace: "monitoring", Port: 0},
		{Name: "loki", Namespace: "monitoring", Port: 65536},
		{Name: "loki", Namespace: "monitoring", Port: 8080, BasePath: "@attacker.example"},
		{Name: "loki", Namespace: "monitoring", Port: 8080, BasePath: "//attacker.example"},
		{Name: "loki", Namespace: "monitoring", Port: 8080, BasePath: "/../other"},
		{Name: "loki", Namespace: "monitoring", Port: 8080, Scheme: "file"},
	} {
		s.Run("invalid Service reference", func() {
			_, err := policy.Resolve(s.T().Context(), &service)
			s.Error(err)
		})
	}

	s.Run("invalid cluster domain", func() {
		policy.ClusterDomain = "cluster.local@attacker.example"
		_, err := policy.Resolve(s.T().Context(), &backend.ServiceRef{Name: "loki", Namespace: "monitoring", Port: 8080})
		s.ErrorContains(err, "invalid cluster DNS domain")
	})
}

func (s *TargetSuite) TestContextClusterDomain() {
	policy := backend.Policy{AllowedNamespaces: []string{"monitoring"}, ClusterDomain: "default.example"}
	service := &backend.ServiceRef{Name: "loki", Namespace: "monitoring", Port: 8080}

	for _, domain := range []string{"cluster-a.example", "cluster-b.example", ""} {
		s.Run("domain "+domain, func() {
			ctx := backend.WithClusterDomain(s.T().Context(), domain)
			target, err := policy.Resolve(ctx, service)
			s.Require().NoError(err)
			want := domain
			if want == "" {
				want = "default.example"
			}
			s.Equal("https://loki.monitoring.svc."+want+":8080", target.URL())
			s.Equal("default.example", policy.ClusterDomain, "resolution must not mutate the shared policy")
		})
	}

	s.Run("rejects invalid contextual domain", func() {
		ctx := backend.WithClusterDomain(s.T().Context(), "cluster.local@attacker.example")
		_, err := policy.Resolve(ctx, service)
		s.ErrorContains(err, "invalid cluster DNS domain")
	})
}

func (s *TargetSuite) TestKialiURLInjectionRegressions() {
	policy := backend.Policy{AllowedNamespaces: []string{"istio-system"}}
	service := backend.ServiceRef{Name: "kiali", Namespace: "istio-system", Port: 20001, BasePath: "/kiali"}

	for _, name := range []string{"example.test:8080#", "x@example.test#", "example.test@"} {
		s.Run("instance name "+name, func() {
			candidate := service
			candidate.Name = name
			_, err := policy.Resolve(s.T().Context(), &candidate)
			s.ErrorContains(err, "invalid backend Service name or namespace")
		})
	}

	for _, namespace := range []string{"not@valid", "x@example.test/", "example.test:443#", "not_a_label:80#"} {
		s.Run("namespace "+namespace, func() {
			candidate := service
			candidate.Namespace = namespace
			_, err := policy.Resolve(s.T().Context(), &candidate)
			s.ErrorContains(err, "invalid backend Service name or namespace")
		})
	}

	for _, root := range []string{"@example.test/", "@example.test/kiali", "//example.test/", "example.test/kiali"} {
		s.Run("web root "+root, func() {
			candidate := service
			candidate.BasePath = root
			_, err := policy.Resolve(s.T().Context(), &candidate)
			s.Error(err)
		})
	}
}

func (s *TargetSuite) TestHTTPRequiresExplicitPermission() {
	address := "http://backend.example/api"
	_, err := (backend.Policy{URL: address}).Resolve(s.T().Context(), &backend.URLRef{URL: address})
	s.ErrorContains(err, "insecure transport permission")

	policy := backend.Policy{URL: address, AllowInsecure: true}
	target, err := policy.Resolve(s.T().Context(), &backend.URLRef{URL: "http://backend.example:80/api"})
	s.Require().NoError(err)
	s.Equal(address, target.URL())

	service := backend.ServiceRef{Name: "loki", Namespace: "monitoring", Port: 8080, Scheme: "http"}
	policy = backend.Policy{AllowedNamespaces: []string{"monitoring"}}
	_, err = policy.Resolve(s.T().Context(), &service)
	s.ErrorContains(err, "insecure transport permission")

	policy.AllowInsecure = true
	target, err = policy.Resolve(s.T().Context(), &service)
	s.Require().NoError(err)
	s.Equal("http://loki.monitoring.svc.cluster.local:8080", target.URL())
}

func (s *TargetSuite) TestNilReferences() {
	for _, ref := range []backend.Reference{nil, (*backend.URLRef)(nil), (*backend.ServiceRef)(nil), (*backend.RouteRef)(nil)} {
		_, err := (backend.Policy{}).Resolve(s.T().Context(), ref)
		s.ErrorContains(err, "reference is required")
	}
}

func (s *TargetSuite) TestDiscoveredRoute() {
	policy := backend.Policy{AllowedNamespaces: []string{"monitoring"}}
	route := &backend.RouteRef{Namespace: "monitoring", Host: "logs.apps.example", BasePath: "/api/logs/v1"}
	target, err := policy.Resolve(s.T().Context(), route)
	s.Require().NoError(err)
	s.Equal("https://logs.apps.example/api/logs/v1", target.URL())

	s.Run("requires trusted namespace", func() {
		_, err := (backend.Policy{}).Resolve(s.T().Context(), route)
		s.ErrorContains(err, "not explicitly trusted")
	})
	s.Run("explicit URL takes precedence", func() {
		_, err := (backend.Policy{URL: "https://configured.example", AllowedNamespaces: policy.AllowedNamespaces}).Resolve(s.T().Context(), route)
		s.ErrorContains(err, "explicitly configured URL")
	})
	for _, host := range []string{"user@attacker.example", "logs.example/path", "logs.example#fragment", "logs.example:443", ""} {
		s.Run("rejects host "+host, func() {
			_, err := policy.Resolve(s.T().Context(), &backend.RouteRef{Namespace: "monitoring", Host: host})
			s.ErrorContains(err, "invalid backend Route host")
		})
	}
}
