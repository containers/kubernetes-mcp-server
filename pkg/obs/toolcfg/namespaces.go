package toolcfg

import (
	"fmt"

	"k8s.io/apimachinery/pkg/util/validation"
)

// ValidateNamespaces requires explicit Kubernetes namespace names.
func ValidateNamespaces(namespaces []string) error {
	for _, namespace := range namespaces {
		if errs := validation.IsDNS1123Label(namespace); len(errs) != 0 {
			return fmt.Errorf("invalid allowed_namespaces entry %q: %s", namespace, errs[0])
		}
	}
	return nil
}
