package auth

import (
	"net/http"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/stretchr/testify/require"
)

func TestContextWithAuthFromRequest(t *testing.T) {
	tests := []struct {
		name         string
		authValue    string
		wantCtxValue string
	}{
		{
			name:         "bearer token is stored in context",
			authValue:    "Bearer my-token",
			wantCtxValue: "Bearer my-token",
		},
		{
			name:      "missing header returns unmodified context",
			authValue: "",
		},
		{
			name:      "non-bearer value is ignored",
			authValue: "Basic dXNlcjpwYXNz",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest("GET", "/test", http.NoBody)
			require.NoError(t, err)
			if tt.authValue != "" {
				req.Header.Set(string(kubernetes.OAuthAuthorizationHeader), tt.authValue)
			}

			ctx := ContextWithAuthFromRequest(t.Context(), req)
			got, _ := ctx.Value(kubernetes.OAuthAuthorizationHeader).(string)
			require.Equal(t, tt.wantCtxValue, got)
		})
	}
}
