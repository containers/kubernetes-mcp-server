package auth

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"k8s.io/client-go/rest"
)

// AuthMode defines the authentication mode
type AuthMode string

const (
	// AuthModeKubeConfig reads the bearer token from the kubeconfig or from the mounted service account token file.
	AuthModeKubeConfig AuthMode = "kubeconfig"
	// AuthModeHeader reads the bearer token from the incoming request's authorization header.
	// The caller must store the token in the context.
	AuthModeHeader AuthMode = "header"
)

const serviceCAFile = "/var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt"

// ParseAuthMode validates and converts a string to AuthMode
func ParseAuthMode(mode string) (AuthMode, error) {
	switch mode {
	case string(AuthModeKubeConfig):
		return AuthModeKubeConfig, nil
	case string(AuthModeHeader):
		return AuthModeHeader, nil
	default:
		return "", fmt.Errorf("invalid auth mode: %q (valid options: %q, %q)", mode, AuthModeKubeConfig, AuthModeHeader)
	}
}

// CAFiles selects the REST-config CA file and the optional mounted service CA.
// Certificate loading and validation are handled by tlsutil.LoadRootCAs.
func CAFiles(restConfig *rest.Config) ([]string, error) {
	if restConfig == nil {
		return nil, fmt.Errorf("no REST config available")
	}
	var files []string
	if restConfig.CAFile != "" {
		files = append(files, restConfig.CAFile)
	}
	if _, err := os.Stat(serviceCAFile); err == nil {
		files = append(files, serviceCAFile)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to access service CA file: %w", err)
	}

	return files, nil
}

func ContextWithAuthFromRequest(ctx context.Context, r *http.Request) context.Context {
	authHeader := r.Header.Get(string(kubernetes.OAuthAuthorizationHeader))
	parts := strings.Fields(authHeader)
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		ctx = context.WithValue(ctx, kubernetes.OAuthAuthorizationHeader, "Bearer "+parts[1])
	}
	return ctx
}
