package auth

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"k8s.io/client-go/rest"
)

// NewClient selects the bearer token and creates a client for an authorized backend.
// Call CloseIdleConnections when retiring the client.
func NewClient(ctx context.Context, cfg *config.Config, restConfig *rest.Config, authMode AuthMode, target backend.Target, timeout time.Duration) (*http.Client, error) {
	token, err := ReadToken(ctx, restConfig, authMode)
	if err != nil {
		return nil, err
	}

	return NewClientWithToken(cfg, restConfig, target, token, timeout)
}

// NewClientWithToken creates a backend client with an already selected bearer token.
// Call CloseIdleConnections when retiring the client.
func NewClientWithToken(cfg *config.Config, restConfig *rest.Config, target backend.Target, token string, timeout time.Duration) (*http.Client, error) {
	if cfg == nil {
		return nil, fmt.Errorf("no server config available")
	}

	caFiles, err := CAFiles(restConfig)
	if err != nil {
		return nil, err
	}

	return backend.NewClient(target, token, backend.Options{
		TLSMinVersion:   cfg.TLSMinVersion.Get(),
		TLSCipherSuites: cfg.TLSCipherSuites.Get(),
		CAData:          restConfig.CAData,
		CAFiles:         caFiles,
		Timeout:         timeout,
	})
}
