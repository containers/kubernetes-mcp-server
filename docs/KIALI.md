## Kiali integration

This server can expose Kiali tools so assistants can query mesh information (e.g., mesh status/graph).

### Enable the Kiali toolset

Enable the Kiali tools via the server TOML configuration file.

Config (TOML):

```toml
toolsets = ["core", "kiali"]

[toolset_configs.kiali]
url = "https://kiali.example" # Endpoint/route to reach Kiali console
# allowed_namespaces = ["istio-system", "openshift-operators"]  # trusted discovery destinations (default istio-system)
# insecure = true  # optional: allow HTTP or skip HTTPS certificate verification, with a warning
# certificate_authority = "/path/to/ca.crt"  # File path to CA certificate
# When url is https and insecure is false, certificate_authority is required.
```

Reachability checks and in-cluster URL discovery run when `enable_target_compatibility_tool_filters` is on, which is the default. With `enable_target_compatibility_tool_filters = false`, Kiali tools are always registered and no `/api/status` probe or CR-based discovery runs.

When that flag is enabled:

- If `url` is set, the server probes `GET {url}/api/status` and only exposes Kiali tools if that call succeeds.
- If `url` is unset and a Kiali CR is present, the server discovers candidate Services and probes `/api/status`. The shared backend policy checks each candidate's Service name, destination namespace, port, base path, and transport settings before sending a request. Service URLs use `<instance>.<namespace>.svc.cluster.local:<port>[/web_root]`.
- `allowed_namespaces` scopes CR listing and authorizes destination namespaces, including any deployment namespace referenced by a CR. Use explicit platform-managed namespaces; the default is `istio-system`. A standalone `"**"` permits cluster-wide discovery and explicitly trusts all namespaces as credential recipients, with a configuration warning. Anyone controlling an eligible backend in a trusted namespace may receive the selected bearer token.
- Discovery retains a Service reference. Each new Kiali client authorizes that reference against the current configuration.

When the `kiali` toolset is enabled with an explicit HTTPS URL and `insecure = false`, `certificate_authority` is still required at config load time.

### Interaction with `require_tls`

When the top-level `require_tls = true` option is enabled, the MCP server rejects outbound `http://` connections (including Kiali API calls). Config load also rejects an explicit `[toolset_configs.kiali].url` that uses `http://`.

In-cluster URL discovery follows the same rule:

- With `require_tls = true`, discovery uses HTTPS with certificate verification. The combination of `require_tls = true` and `insecure = true` is rejected by configuration validation.
- With `require_tls = false` and `insecure = false`, requests also require verified HTTPS.
- With `require_tls = false` and `insecure = true`, HTTPS is preferred and HTTP is allowed as a fallback. Insecure requests emit a contextual warning. CR fields like `web_schema` or identity paths do not choose the transport policy.
- With `require_tls`, clusters that only expose plain HTTP on the in-cluster Service will not succeed via discovery; set `[toolset_configs.kiali].url` to an HTTPS endpoint (route, ingress, or gateway).

When `require_tls` is on and discovery cannot find a reachable HTTPS endpoint, set `[toolset_configs.kiali].url` to the HTTPS URL you use to reach Kiali (console route, ingress, or gateway). Provide `certificate_authority` when verification is required (`insecure = false`).

Status probes and API calls use the same destination-bound backend client. Configure the final endpoint directly: redirects are rejected. A configured CA file that cannot be read or parsed causes the request to fail.

#### HTTP-only installations

After upgrading, Kiali installations that only serve HTTP (often on port `20001`) need these settings:

```toml
require_tls = false

[toolset_configs.kiali]
insecure = true
```

`require_tls = false` alone no longer allows HTTP. Without `insecure = true`, HTTP discovery and status probes are blocked, and Kiali tools may be missing from `tools/list`.

`insecure = true` also disables HTTPS certificate verification and allows bearer tokens to be sent over HTTP.

For the other backend upgrade steps, see [Backend connection changes](configuration-changes.md#backend-connection-changes).

### How authentication works

- Kiali uses the bearer token from the derived Kubernetes REST configuration. Depending on `cluster_auth_mode`, this is the caller's token (after token exchange when configured) or the kubeconfig/in-cluster ServiceAccount token.
- The shared backend client attaches that selected token to authorized Kiali requests. Credential selection follows the existing Kubernetes provider flow.
- Kiali enforces access with that token (namespace get/list and, for writes and logs, resource RBAC). Tools advertise this as [RBAC metadata](tool-rbac-metadata.md):
  - **Bounded** for tools whose Kubernetes checks are derivable from arguments or a finite kind enum (logs, resource details, Istio config read/write, metrics/traces namespace gate, traffic graph). On OpenShift, resource/graph declarations also include `deploymentconfigs` and `routes` from the operator's viewer role.
  - **Unbounded** for mesh-wide status and mesh cluster listing, where Kiali aggregates control-plane and observability backends that cannot be expressed as a finite Kubernetes requirement set.

Binding the caller's identity to the operator-provided `kiali-viewer` (read) or `kiali` (read/write) ClusterRole remains the practical way to grant the full surface those tools may need.

### Multi-cluster support

Kiali can manage multiple Kubernetes clusters within an Istio service mesh. Most Kiali tools accept an optional `meshCluster` parameter to target a specific mesh cluster. When omitted, Kiali defaults to its home cluster (where Kiali is deployed).

Use `<toolset>_list_mesh_clusters` (e.g. `kiali_list_mesh_clusters`) to discover available mesh cluster names before calling other tools. The `name` field from that response is the only valid value for `meshCluster`.

Kiali tools and prompts are not cluster-aware: the MCP server does not inject a `context` parameter on them. Use `meshCluster` to select mesh scope. Core Kubernetes tools still use `context` when multi-cluster is enabled.

### Multicluster evaluations

Multicluster mcpchecker tasks live under `evals/tasks/kiali/multicluster/`. They exercise Kiali tools against a primary-remote Kind setup (`east` home cluster, `west` remote cluster).

**Requirements:** Kiali **master** (dev image) — MCP tools such as `list_clusters` are not yet in released Kiali tags. Use a local Kiali checkout on master with `ai/mcp/list_clusters/`.

```bash
# Setup (~15–30 min)
KIALI_SRC=~/dev/kiali_sources/kiali make setup-kiali-multicluster

# MCP server (terminal 1)
TOOLSETS=core,config,kiali MCP_CONFIG_DIR=dev/config/mcp-configs-multicluster make run-server

# Evals (terminal 2) — same model credentials as other mcpchecker evals
export MODEL_BASE_URL="https://api.openai.com/v1"
export MODEL_KEY="sk-..."
make run-evals-multicluster
```

Useful targets (all in `build/kiali.mk`):

| Target | Purpose |
|--------|---------|
| `setup-kiali-multicluster` | Create east/west Kind clusters, deploy Kiali, write `dev/config/mcp-configs-multicluster/kiali.toml` |
| `redeploy-kiali-multicluster-dev` | Rebuild Kiali dev image when `list_clusters` is missing |
| `run-evals-multicluster` | Run the 6 multicluster eval tasks |
| `kind-delete-multicluster` | Tear down east/west clusters |

Verify `list_clusters` before running evals:

```bash
KIALI_URL=$(grep url dev/config/mcp-configs-multicluster/kiali.toml | cut -d'"' -f2)
curl -sk -X POST "${KIALI_URL}api/chat/mcp/list_clusters" \
  -H 'Content-Type: application/json' -d '{"mcp_mode":true}' | jq .
```

### Troubleshooting

- Kiali tools missing from `tools/list` → set `[toolset_configs.kiali].url` or ensure a Kiali CR is installed so the in-cluster Service URL can be discovered.
- Kiali tools missing with `require_tls = true` → discovery uses HTTPS only; set `[toolset_configs.kiali].url` to your HTTPS Kiali endpoint if in-cluster HTTP is all that is available.
- Kiali tools missing after upgrading an HTTP-only installation → follow the [HTTP-only setup](#http-only-installations). Setting `require_tls = false` alone does not allow HTTP.
- Tools still missing with a Kiali CR installed → `GET {url}/api/status` is probably failing (often **401**). Bind the MCP ServiceAccount to **`kiali-viewer`** and re-test the curl probe above from the MCP pod.
- Invalid or unreachable URL → ensure `[toolset_configs.kiali].url` is a valid `http(s)://host` URL and that `GET {url}/api/status` succeeds from the MCP server with the MCP server's bearer token.
- TLS certificate validation:
  - If `[toolset_configs.kiali].url` uses HTTPS and `[toolset_configs.kiali].insecure` is false, you must set `[toolset_configs.kiali].certificate_authority` with the path to the CA certificate file. Relative paths are resolved relative to the directory containing the config file.
  - For non-production environments you can set `[toolset_configs.kiali].insecure = true` to skip certificate verification.
- Multicluster eval: `Tool 'list_clusters' not found` → Kiali too old; run `KIALI_SRC=~/path/to/kiali make redeploy-kiali-multicluster-dev`
- Multicluster eval: agent returns empty output → check `MODEL_BASE_URL` / `MODEL_KEY` (same credentials as other mcpchecker evals)
