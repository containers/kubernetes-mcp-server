package backend

import (
	"context"
	"fmt"

	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"k8s.io/apimachinery/pkg/util/validation"
)

// AllowsAllNamespaces reports whether the scope is an explicit standalone wildcard.
func AllowsAllNamespaces(namespaces []string) bool {
	return len(namespaces) == 1 && (namespaces[0] == "*" || namespaces[0] == "**")
}

// ValidateNamespaces accepts namespace names or a standalone wildcard.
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

// WarnWildcardNamespaces logs the trust delegated by a wildcard namespace scope.
func WarnWildcardNamespaces(ctx context.Context, toolset string, namespaces []string) {
	if AllowsAllNamespaces(namespaces) {
		klogutil.LogWarn(klogutil.FromContext(ctx),
			"Wildcard backend access trusts every namespace and may send the selected bearer token to tenant-managed backends. Set allowed_namespaces to platform-managed namespaces to restrict access.",
			klogutil.Field("toolset", toolset))
	}
}
