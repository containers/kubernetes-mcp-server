package toolcfg

import (
	"context"
	"fmt"

	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"k8s.io/apimachinery/pkg/util/validation"
)

// AllNamespaces is the wildcard for querying instances in any namespace.
const AllNamespaces = "*"

// AllowsAllNamespaces reports whether discovery queries can use any namespace.
func AllowsAllNamespaces(namespaces []string) bool {
	return len(namespaces) == 0 || (len(namespaces) == 1 && namespaces[0] == AllNamespaces)
}

// WarnWildcardQueries logs the effective scope when discovered queries use the wildcard.
func WarnWildcardQueries(ctx context.Context, toolset string, namespaces []string) {
	if AllowsAllNamespaces(namespaces) {
		klogutil.LogWarn(klogutil.FromContext(ctx),
			"Wildcard queries can send the configured bearer token to tenant-managed gateways. Set allowed_namespaces to restrict queries to platform-managed namespaces.",
			klogutil.Field("toolset", toolset))
	}
}

// ValidateNamespaces accepts literal Kubernetes namespace names or a standalone wildcard.
func ValidateNamespaces(namespaces []string) error {
	if AllowsAllNamespaces(namespaces) {
		return nil
	}
	for _, namespace := range namespaces {
		if errs := validation.IsDNS1123Label(namespace); len(errs) != 0 {
			return fmt.Errorf("invalid allowed_namespaces entry %q: %s", namespace, errs[0])
		}
	}
	return nil
}
