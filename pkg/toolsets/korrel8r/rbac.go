package korrel8r

import "github.com/containers/kubernetes-mcp-server/pkg/api"

// rbacKorrel8rDiscovery is the conservative upper bound for Korrel8r tools:
// with no configured url they list Korrel8r Services in all namespaces and,
// with use_route, read OpenShift Routes.
func rbacKorrel8rDiscovery() *api.RBACMetadata {
	return api.RBACBounded(
		api.RBACRequirement{
			Verbs:     []string{"list"},
			Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "services"}},
			Namespace: &api.RBACNamespace{AllNamespaces: true},
		},
		api.RBACRequirement{
			Verbs:     []string{"get", "list"},
			Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{APIGroup: "route.openshift.io", Resource: "routes"}},
			Namespace: &api.RBACNamespace{AllNamespaces: true},
		},
	)
}
