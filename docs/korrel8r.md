# Korrel8r (`observability/korrel8r`)

The opt-in Korrel8r toolset correlates Kubernetes resources with logs, metrics,
alerts, traces, and other domains supported by a separate [Korrel8r](https://korrel8r.github.io/korrel8r/)
REST service. The upstream Korrel8r MCP module owns the tool schemas and
handlers; this server prefixes their names with `korrel8r_`. The service, not
this MCP server, owns the correlation rules, stores, and traversal costs.

## Correlation

Use `korrel8r_list_domains` and `korrel8r_help` to explore available data.
Start from a query for an actual resource, explore correlations with
`korrel8r_create_neighbors_graph` or `korrel8r_create_goals_graph`, then
inspect returned queries with `korrel8r_get_objects`. Only report relationships
and signals evidenced by responses; graph contents depend on the Korrel8r
service and its stores. Calls report an error when the endpoint is missing or unreachable.

## Configuration and authentication

```toml
toolsets = ["core", "config", "observability/korrel8r"]

[toolset_configs."observability/korrel8r"]
url = "https://korrel8r.example.com" # optional: discovery is used when unset
# auth_mode = "header"  # default: forward this MCP caller's bearer token
# auth_mode = "kubeconfig" # instead forward the kubeconfig/ServiceAccount bearer token
# timeout = "2m"         # per-call backstop; change if traversals take longer
# use_route = true       # resolve discovered instances through OpenShift Routes
```

`url` must be an HTTP(S) base URL, optionally with a path; userinfo, query,
and fragment are unsupported. With a configured `url` the backend endpoint is
global, not selected by Kubernetes context, and the korrel8r tools make no
Kubernetes API calls: their RBAC declarations require no Kubernetes
permissions.

### Discovery

When `url` is unset, the toolset discovers Korrel8r Services in the cluster:
Services labelled `app.kubernetes.io/name=korrel8r` in any namespace that
have exactly one port or, with `use_route`, a Route (other Services are
ignored). As for the tempo and loki toolsets, every korrel8r tool takes
optional `korrel8rNamespace` and `korrel8rName` arguments naming the instance
to call; `korrel8r_list_instances` lists the valid values (see below). When the
arguments are omitted, a single discovered instance is used automatically;
with several, the call returns an error listing the instances. The arguments
are resolved by this server to the instance URL and are not forwarded to
Korrel8r.

With a configured `url` there is no instance to choose: the instance
arguments and `korrel8r_list_instances` are not offered, and the tool schemas
are exactly Korrel8r's. A client still using a tool list fetched before a
configuration reload gets an error from `korrel8r_list_instances`, and its
instance arguments are ignored.

Discovered URLs are always `https`, either in-cluster service DNS
(`https://<name>.<namespace>.svc:<port>`) or, with `use_route = true`, the
host of the OpenShift Route with the same name as the Service. Route lookups
fall back to service DNS when no Route is found, so `use_route` also works on
clusters without Routes. `use_route` lets the server run outside the cluster,
where service DNS is unreachable; the discovery label, the Route naming and
the https scheme follow the tempo and loki toolsets.

Discovery runs on every call (one Service list), so instances added or removed
are noticed immediately. No choice is remembered between calls.

#### Trust

Discovery trusts a label. Tempo and loki discovery trusts operator-managed
custom resources, which only administrators normally create; here, anyone who
can create a Service in any namespace can add one labelled
`app.kubernetes.io/name=korrel8r`. Such a Service is listed like any other, and
if it is the only one, or is named in the instance arguments, korrel8r tools
send requests to it, including the caller's bearer token in `header` auth mode.
An extra labelled Service also turns the single-instance case into the
several-instances error. Use discovery only where creating Services is
restricted to trusted users, or set `url` to pin the endpoint. Discovery uses
the caller's own Kubernetes permissions, so callers only see Services they can
list.

### The `korrel8r_list_instances` tool

`korrel8r_list_instances` takes no arguments and lists the discovered
instances, each with `korrel8rNamespace`, `korrel8rName` and `url`. Pass the
`korrel8rNamespace` and `korrel8rName` of an instance to the other korrel8r
tools to call it; only discovered instances can be named.

Each HTTPS request carries the caller's bearer token; `header`
forwards the bearer token from the MCP request, while `kubeconfig` forwards the
bearer token (`token` or `tokenFile`) of the configured kubeconfig or the
in-cluster ServiceAccount. Only bearer tokens are forwarded: kubeconfigs that
authenticate with client certificates or exec plugins (common for minikube,
kind and cloud providers) send no credentials, so the backend sees anonymous
requests. The Korrel8r service decides what that identity may access. With
`kubeconfig`, all callers share that identity.

As for the other observability backends, bearer tokens are sent only over
HTTPS: an `http://` endpoint receives anonymous requests in either auth mode.
Tokens are sent only to the configured origin (scheme, host and port). A
redirect to another origin fails, and HTTPS-to-HTTP redirects are refused.

The HTTP client defaults to a 2-minute timeout; set `timeout` above the
Korrel8r service's traversal timeout if it is configured to return partial
results. `max_backend_response_bytes` caps each REST response (default 4 MiB;
`0` disables the cap), including reads by Korrel8r's own client.
`max_result_bytes` bounds the completed MCP result. Increase these limits
only when your service returns larger results; use constrained queries to
avoid large graph or object responses. TLS certificate verification uses the
system pool plus the Kubernetes REST config CA and mounted service CA.
Private backend certificates require a trusted CA (for example via
`SSL_CERT_FILE`); insecure TLS is not supported. If `require_tls = true`,
HTTP endpoints are rejected.

For HTTPS backends, use an endpoint reachable from the MCP server with a
trusted certificate for its hostname. Forwarding TLS to `https://localhost`
does not verify a certificate issued for a Service DNS name; do not disable
TLS verification to work around this. In-cluster installations can use
service DNS directly.

## Optional OpenShift console integration

On OpenShift, `korrel8r_get_console` and `korrel8r_show_in_console` can interact
with an OpenShift console connected as the same user to **the same Korrel8r
instance**. These tools use Korrel8r's REST session endpoints; the console
integration and UI are not provided by this toolset. A shared `kubeconfig`
identity cannot keep separate users' console sessions. Without a connected
console, these two tools return an error. Correlation works independently.

These two tools are advertised only on OpenShift. On other clusters they are
hidden, so they do not distract an agent that has no console to link to. The
check looks for the `route.openshift.io/v1` API and fails open: if discovery
fails, the tools stay visible. Setting
`enable_target_compatibility_tool_filters = false` advertises them everywhere.

To hide them on OpenShift as well, for example when the agent has no console
access, disable them by name:

```toml
disabled_tools = ["korrel8r_get_console", "korrel8r_show_in_console"]
```

## Troubleshooting

| Symptom | Check |
|---|---|
| `no usable korrel8r Service found` | No Service labelled `app.kubernetes.io/name=korrel8r` with exactly one port (or a Route with `use_route`) exists; fix or deploy one, or set `url`. |
| `N korrel8r instances found` | Several instances: pass `korrel8rNamespace` and `korrel8rName` (see `korrel8r_list_instances`), or pin one with `url`. |
| Unauthorized with an `http://` URL | Bearer tokens are only sent over HTTPS; use an `https://` endpoint. |
| `refusing to send credentials` | The service redirected to another origin; configure the URL it redirects to. |
| Unauthorized or no data | Check the caller's token, or that the kubeconfig has a bearer token for `auth_mode = "kubeconfig"`; then backend RBAC and service stores. |
| Unknown CA | Trust the configured backend's CA; keep hostname verification enabled. |
| Response too large | Reduce query volume or adjust `max_backend_response_bytes` and `max_result_bytes`. |
| Timeout | Check Korrel8r service health/traversal timeout and the configured per-call `timeout`. |
| OpenShift console tools return an error | If using the optional console integration, connect the console as the same user to the same Korrel8r service. |
| OpenShift console tools are missing | They are advertised only on OpenShift. Check that the cluster serves `route.openshift.io/v1` and that they are not listed in `disabled_tools`. |
