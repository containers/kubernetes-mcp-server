package korrel8r

import "github.com/containers/kubernetes-mcp-server/pkg/api"

// rbacKorrel8rDiscovery is the access needed to discover Korrel8r instances:
// with no configured url every tool call lists Korrel8r Services in all
// namespaces and, with use_route, reads OpenShift Routes. With a configured
// url the tools make no Kubernetes API calls and declare no requirements.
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
