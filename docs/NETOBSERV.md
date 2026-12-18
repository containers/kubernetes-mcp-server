# NetObserv integration

This server exposes tools that call the [NetObserv](https://github.com/netobserv-network-observability/netobserv-operator) console plugin backend API (flows, metrics, export). The toolset targets OpenShift clusters with the NetObserv operator installed. On other Kubernetes distributions, use an HTTPS endpoint or explicitly allow HTTP as described under [TLS](#tls).

For upgrade steps, see [Backend connection changes](configuration-changes.md#backend-connection-changes).

Namespace and workload discovery use the **core** Kubernetes toolset; Prometheus rules and Alertmanager silences belong in the **observability/metrics** toolset, not here.

## Prerequisites

- NetObserv operator and console plugin running (default plugin Service: `netobserv-plugin` in namespace `netobserv`, port `9001`).
- MCP server network access to the plugin API (in-cluster Service URL or explicit `url`).

## Enable the NetObserv toolset

Add the toolset to your TOML configuration:

```toml
toolsets = ["core", "netobserv"]

# Optional on OpenShift in-cluster: omit keys below to use operator-aligned defaults.
[toolset_configs.netobserv]
# url = "https://netobserv-plugin.netobserv.svc.cluster.local:9001"
# namespace = "netobserv"
# service = "netobserv-plugin"
# port = 9001
```

When `netobserv` is listed in `toolsets`, configuration is loaded from `[toolset_configs.netobserv]` if present. With default settings and no `url`, the plugin endpoint is `https://netobserv-plugin.netobserv.svc.cluster.local:9001`. On OpenShift, the projected service CA at `/var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt` is used when present. FlowCollector detection may select the Service and port, but cannot authorize a different namespace: set `namespace` explicitly for installations outside `netobserv`.

### Cluster compatibility filtering

With `enable_target_compatibility_tool_filters` on (the default), all three
NetObserv tools are hidden unless at least one target cluster exposes the
`flows.netobserv.io` `FlowCollector` kind in any served API version.

An explicit, nonblank `[toolset_configs.netobserv].url` bypasses the API-presence
check, supporting external plugins, port-forwards, and mock backends. It does not
bypass backend configuration checks: tools may still be omitted when their
backends are disabled. A blank or whitespace-only URL does not bypass the
API-presence check; neither do `namespace`, `service`, or `port` overrides.
Disabling compatibility filtering skips the API-presence check but does not
change backend configuration checks.

Discovery errors follow the provider's existing fail-open policy: tools remain
available rather than treating an uncertain result as confirmed absence. Changes
to the API groups or configuration are handled by the existing
cluster-state/configuration reload paths.

API presence is an installation signal, not a plugin health check. It should not
be treated as verification that a FlowCollector instance exists, the plugin is
reachable, or the caller is authorized. Authentication and plugin authorization
still apply when tools run.

### Tools

| Tool | Description |
|------|-------------|
| `netobserv_list_flows` | Flow records from Loki |
| `netobserv_get_flow_metrics` | Aggregated flow metrics |
| `netobserv_export_flows` | Export flows as CSV |

## How authentication works

- The server reads the bearer token from the **Kubernetes REST config** for the current tool call (`rest.Config.BearerToken`).
- That token is sent as `Authorization: Bearer …` to the NetObserv plugin.
- **HTTP `Authorization` from MCP clients is not required** when the server uses in-cluster ServiceAccount or kubeconfig credentials (typical Helm deployment).
- Do **not** enable `require_oauth` unless you also deploy a separate OAuth front end for MCP clients. Without that, HTTP clients cannot complete OAuth.

| Credential source | NetObserv API calls use |
|-------------------|-------------------------|
| In-cluster ServiceAccount (Helm default) | Pod SA token |
| `cluster_auth_mode = "kubeconfig"` | Always kubeconfig/SA (client Bearer ignored) |
| `cluster_auth_mode = "passthrough"` + client Bearer | Client token (only if you intentionally pass user tokens) |

For a **shared Helm deployment**, use the pod ServiceAccount for Kubernetes API and NetObserv access.

## Helm deployment (OpenShift)

Use the chart example values and expose the release via Route or Gateway API. The pod ServiceAccount provides credentials; leave `extraContainers` empty unless you add your own OAuth proxy.

Example install:

```bash
helm upgrade -i kubernetes-mcp-server oci://ghcr.io/containers/charts/kubernetes-mcp-server \
  -n kubernetes-mcp-server --create-namespace \
  -f charts/kubernetes-mcp-server/examples/values-openshift-netobserv.yaml \
  --set ingress.host=kubernetes-mcp-server.apps.<cluster-domain>
```

See [charts/kubernetes-mcp-server/examples/README.md](../charts/kubernetes-mcp-server/examples/README.md) for the full values file and RBAC notes.

Recommended settings (also in the example file):

- `openshift: true`
- `serviceAccount.automountToken: true`
- `config.toolsets` includes `netobserv`
- `config.cluster_auth_mode: kubeconfig`
- `require_oauth` left disabled (default)
- `extraContainers: []` (no separate OAuth proxy container)

### RBAC

Grant the release ServiceAccount permission to:

1. Use core Kubernetes tools (for example bind `view` or a custom ClusterRole).
2. Call the NetObserv plugin API (the plugin enforces Kubernetes RBAC for the token). On OpenShift with NetObserv
   multi-tenancy this means the operator-provided reader ClusterRoles:
   - `netobserv-loki-reader` — `get` on `network.loki.grafana.com` (resourceName `logs`); required by `netobserv_list_flows` and `netobserv_export_flows`.
   - `netobserv-metrics-reader` — `create` on `pods.metrics.k8s.io` (Thanos query authorization); required by `netobserv_get_flow_metrics`.

   The tools derive their RBAC metadata from the FlowCollector. LokiStack advertises the bounded Loki reader requirement;
   other Loki modes omit the declaration because their backend permissions cannot be inferred. If detection fails,
   the tools fail open with `unbounded` metadata.

### TLS

Verified HTTPS is the default on all clusters. Trust combines system roots, Kubernetes REST-config CA data/files, and the configured `certificate_authority` (including the optional OpenShift service CA). HTTP and unverified HTTPS require explicit `insecure = true` and emit a warning; `require_tls = true` rejects that setting. On non-OpenShift clusters, synthesized URLs use HTTP only with `insecure = true`. Requests are bound to the authorized backend's origin and base path and do not follow redirects.

On OpenShift, synthesized URLs stay HTTPS even with `insecure = true`. To connect to an HTTP-only plugin there, also set `url` to its `http://` endpoint and leave top-level `require_tls = false`.

Global `tls_min_version` / `tls_cipher_suites` (and `TLS_MIN_VERSION` / `TLS_CIPHER_SUITES` env overrides) apply to the NetObserv HTTP client. See [configuration.md](configuration.md#server-settings).

## Configuration reference

| Field | Default (OpenShift in-cluster) | Description |
|-------|--------------------------------|-------------|
| `url` | built from `namespace` / `service` / `port` | Plugin base URL |
| `namespace` | `netobserv` | Trusted plugin Service namespace; detected destinations must remain in this namespace |
| `service` | `netobserv-plugin` | Plugin Service name |
| `port` | `9001` | Plugin port |
| `insecure` | `false` | Explicitly permit HTTP or unverified HTTPS; rejected with `require_tls = true` |
| `certificate_authority` | auto: service CA on OCP | CA file path for HTTPS |
| `loki_enabled` | autodetected | Manual Loki enablement override when FlowCollector detection is unavailable or needs overriding |
| `loki_mode` | autodetected | Manual Loki mode override, such as `LokiStack`, `Manual`, or `Monolithic` |
| `prometheus_enabled` | autodetected | Manual Prometheus enablement override |
| `prometheus_mode` | autodetected | Manual Prometheus mode override, such as `Auto` or `Manual` |

## Local development

```toml
toolsets = ["core", "netobserv"]

[toolset_configs.netobserv]
url = "https://127.0.0.1:9001"
insecure = true
```

Port-forward the plugin Service, then run MCP locally with `KUBECONFIG` after `oc login`. The server uses your kubeconfig token for NetObserv.

## Troubleshooting

| Symptom | What to check |
|---------|----------------|
| `netobserv plugin URL not configured` | Enable toolset; on non-OCP set `url` or `namespace` / `service` / `port` |
| Unknown CA | Set `certificate_authority` or ensure the service CA is mounted; system and REST-config roots are also trusted |
| Namespace is not explicitly trusted | Set `namespace` to the platform-managed namespace hosting the plugin |
| HTTP requires insecure transport permission | Use verified HTTPS, or explicitly opt into `insecure = true` for development |
| 401/403 from plugin | ServiceAccount RBAC must allow NetObserv API access for that token |
| HTTP MCP 401 on all requests | `require_oauth = true` without an OAuth proxy in front of the server — disable `require_oauth` or add OAuth termination |

## Per-user OAuth (optional)

If you deploy a separate OAuth proxy in front of this server, clients authenticate there and may send a user Bearer token. NetObserv then uses that token when `cluster_auth_mode` is `passthrough`. That differs from the Helm example above, which uses the pod ServiceAccount via `cluster_auth_mode = kubeconfig`.

## OAuth and MCP Shield

[MCP Shield](https://github.com/jpinsonn/mcp-shield) can terminate OAuth for MCP clients and forward a user Bearer token to this server. NetObserv then uses that user token when `cluster_auth_mode` is `passthrough`. That is a separate deployment model from the Helm example above.

## Evaluations

Agent evaluation tasks for this toolset live under [`evals/tasks/netobserv/`](../evals/tasks/netobserv/). Each task deploys the mock console plugin via `shared/setup-mock.sh` (Minikube/local) so evals are self-contained. On OpenShift you can run the same tasks against a real FlowCollector.

```bash
export MODEL_BASE_URL='https://your-api-endpoint/v1'
export MODEL_KEY='your-api-key'
make minikube-create-cluster   # if needed
make run-netobserv-evals   # mock + MCP server + mcpchecker (target: >= 80% pass rate)
```

Manual steps: `make setup-netobserv`, `make run-server TOOLSETS=core,netobserv MCP_CONFIG_DIR=dev/config/mcp-configs`, `make run-evals EVAL_LABEL_SELECTOR=suite=netobserv`.

Maintainers can trigger CI by submitting a PR review containing `/run-mcpchecker netobserv`. See [evals/README.md](../evals/README.md) and [evals/tasks/netobserv/README.md](../evals/tasks/netobserv/README.md).
