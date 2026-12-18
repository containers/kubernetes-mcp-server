package backend

import "context"

type clusterDomainKey struct{}

// WithClusterDomain attaches the operator-configured domain for the selected target.
func WithClusterDomain(ctx context.Context, domain string) context.Context {
	return context.WithValue(ctx, clusterDomainKey{}, domain)
}

// ClusterDomain returns the selected target's domain or the configured global default.
func ClusterDomain(ctx context.Context, defaultDomain string) string {
	if domain, _ := ctx.Value(clusterDomainKey{}).(string); domain != "" {
		return domain
	}
	return defaultDomain
}
