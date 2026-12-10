package toolcfg

import (
	"fmt"

	"k8s.io/apimachinery/pkg/util/validation"
)

// AllNamespaces is the wildcard for querying any namespace without credentials.
const AllNamespaces = "*"

// AllowsAllNamespaces reports whether discovery queries can use any namespace.
func AllowsAllNamespaces(namespaces []string) bool {
	return len(namespaces) == 0 || (len(namespaces) == 1 && namespaces[0] == AllNamespaces)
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
