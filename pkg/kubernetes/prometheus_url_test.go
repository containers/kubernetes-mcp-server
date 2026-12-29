package kubernetes

import (
	"context"
	"strings"
	"testing"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/stretchr/testify/suite"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type PrometheusURLSuite struct {
	suite.Suite
}

func TestPrometheusURL(t *testing.T) {
	suite.Run(t, new(PrometheusURLSuite))
}

// prometheusKubeconfig writes a kubeconfig with one cluster and context per
// payload key, and returns a config that points to it.
func prometheusKubeconfig(t *testing.T, payloads map[string]string) *config.Config {
	kubeconfig := clientcmdapi.NewConfig()
	for name, payload := range payloads {
		cluster := &clientcmdapi.Cluster{Server: "https://127.0.0.1:1"}
		if payload != "" {
			cluster.Extensions = map[string]apiruntime.Object{caExtensionName: &apiruntime.Unknown{Raw: []byte(payload)}}
		}
		kubeconfig.Clusters[name] = cluster
		kubeconfig.Contexts[name] = &clientcmdapi.Context{Cluster: name}
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, ok := payloads[name]; ok {
			kubeconfig.CurrentContext = name
			break
		}
	}
	path := test.KubeconfigFile(t, kubeconfig)
	return test.Must(config.ReadToml(t.Context(), []byte(`
		kubeconfig = "`+strings.ReplaceAll(path, `\`, `\\`)+`"
	`)))
}

func (s *PrometheusURLSuite) TestPrometheusURL() {
	twoClusters := map[string]string{
		"a": `{"prometheusURL":"https://a.example.com/thanos"}`,
		"b": `{"prometheusURL":"https://b.example.com/thanos"}`,
	}

	s.Run("non-default context without token uses that cluster's URL", func() {
		manager, err := NewKubeconfigManager(s.T().Context(), prometheusKubeconfig(s.T(), twoClusters), "b")
		s.Require().NoError(err)

		derived, err := manager.Derived(s.T().Context())
		s.Require().NoError(err)

		got, err := derived.PrometheusURL()
		s.Require().NoError(err)
		s.Equal("https://b.example.com/thanos", got)
	})

	s.Run("non-default context with token uses that cluster's URL", func() {
		manager, err := NewKubeconfigManager(s.T().Context(), prometheusKubeconfig(s.T(), twoClusters), "b")
		s.Require().NoError(err)

		derived, err := manager.Derived(context.WithValue(s.T().Context(), HeaderKey("Authorization"), "Bearer aiTana-julIA"))
		s.Require().NoError(err)

		got, err := derived.PrometheusURL()
		s.Require().NoError(err)
		s.Equal("https://b.example.com/thanos", got)
	})

	s.Run("cluster without the key has no URL", func() {
		cfg := prometheusKubeconfig(s.T(), map[string]string{"a": twoClusters["a"], "c": ""})
		manager, err := NewKubeconfigManager(s.T().Context(), cfg, "c")
		s.Require().NoError(err)

		derived, err := manager.Derived(s.T().Context())
		s.Require().NoError(err)

		got, err := derived.PrometheusURL()
		s.Require().NoError(err)
		s.Empty(got)
	})

	invalid := map[string]string{
		`{"prometheusURL":"not-a-url"}`:           "invalid prometheusURL",
		`{"prometheusURL":"ftp://a.example.com"}`: "invalid prometheusURL",
		`{"prometheusURL":"https:///thanos"}`:     "invalid prometheusURL",
		`"text"`:                                  "invalid kubernetes-mcp-server extension",
		`[]`:                                      "invalid kubernetes-mcp-server extension",
	}
	for payload, want := range invalid {
		s.Run("payload "+payload+" keeps the manager and fails PrometheusURL", func() {
			cfg := prometheusKubeconfig(s.T(), map[string]string{"a": payload})
			manager, err := NewKubeconfigManager(s.T().Context(), cfg, "a")
			s.Require().NoError(err)

			derived, err := manager.Derived(s.T().Context())
			s.Require().NoError(err)

			_, err = derived.PrometheusURL()
			s.Require().Error(err)
			s.Contains(err.Error(), want)
			s.Contains(err.Error(), `context "a"`)
		})
	}

	s.Run("value that is not a string is rejected and keeps caURL readable", func() {
		cfg := prometheusKubeconfig(s.T(), map[string]string{"a": `{"caURL":"https://ca.example.com/","prometheusURL":123}`})
		raw, err := clientcmd.LoadFromFile(cfg.KubeConfig.Get())
		s.Require().NoError(err)

		_, err = prometheusURLOfContext(raw, "a")

		s.Require().Error(err)
		s.Contains(err.Error(), "prometheusURL")
		s.Contains(err.Error(), "invalid kubernetes-mcp-server extension")
		s.Equal("https://ca.example.com/", caURLFromClusterExtensions(raw.Clusters["a"]))
	})
}
