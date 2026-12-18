# Configuration Changes
- [Backend connection changes](#backend-connection-changes)
  - [Endpoints and namespace access](#endpoints-and-namespace-access)
  - [HTTP and certificate verification](#http-and-certificate-verification)
  - [NetObserv discovery](#netobserv-discovery)
  - [Redirects and URL validation](#redirects-and-url-validation)
- [Unified configuration surface](#unified-configuration-surface)
  - [Dropped CLI flags](#dropped-cli-flags)
  - [Drop-in directory](#drop-in-directory)
  - [Environment variables](#environment-variables)
  - [Bootstrap env rename](#bootstrap-env-rename)
  - [Unknown keys](#unknown-keys)
  - [SIGHUP](#sighup)
  - [Stdio and OAuth](#stdio-and-oauth)
  - [Vectors at a glance](#vectors-at-a-glance)
  - [Migration examples](#migration-examples)
- [Upgrading from 0.0.66](#upgrading-from-0066)
- [Upgrading from 0.1.z](#upgrading-from-01z)
  - [Target compatibility filters on by default](#target-compatibility-filters-on-by-default)

This document records configuration changes that may require action when upgrading between releases. Add newer release transitions as separate sections so upgrade guidance remains available without cluttering the current [configuration reference](configuration.md).

## Backend connection changes

Backend clients now check where a request is going before attaching a bearer token. Review these settings before upgrading.

### Endpoints and namespace access

| Toolset | Change | What to do |
|---------|--------|------------|
| Metrics | The implicit `http://localhost:9090` Prometheus endpoint was removed. Prometheus queries fail without `prometheus_url`. | Set `prometheus_url`. Alertmanager tools still need their own `alertmanager_url`. |
| Logs and traces | Omitted or empty `allowed_namespaces` now permits no queries against discovered backends. It previously defaulted to `["*"]`. | List the namespaces that host your Loki and Tempo instances. |
| Korrel8r and alert-management | HTTP endpoints are rejected, even without a bearer token and with `require_tls = false`. They previously allowed HTTP without credentials. Neither toolset has an `insecure` option. | Configure a verified HTTPS endpoint. HTTP URLs fail configuration loading. |

For example:

```toml
[toolset_configs."observability/metrics"]
prometheus_url = "https://prometheus.example.com"
alertmanager_url = "https://alertmanager.example.com"

[toolset_configs."observability/logs"]
allowed_namespaces = ["openshift-logging"]

[toolset_configs."observability/traces"]
allowed_namespaces = ["tracing"]
```

Loki and Tempo instance listing stays cluster-wide, subject to Kubernetes permissions. Listing an instance does not authorize queries against it. A configured `loki_url` or `tempo_url` authorizes that explicit endpoint instead of using discovery.

A standalone `allowed_namespaces = ["*"]` or `["**"]` restores all-namespace access and logs a warning. Anyone controlling an eligible backend in those namespaces may receive the selected bearer token. Prefer namespaces managed by your platform team.

### HTTP and certificate verification

Kiali, NetObserv, logs, traces, and metrics require verified HTTPS by default. To permit HTTP, set the toolset's `insecure = true` and the top-level `require_tls = false`. Setting `require_tls = false` alone does not permit HTTP.

`insecure = true` also disables HTTPS certificate verification. There is no separate setting for allowing HTTP while keeping HTTPS verification enabled. The combination of `require_tls = true` and `insecure = true` is rejected.

Logs, traces, and metrics previously rejected `insecure = true`. They now accept it under the rules above. **When HTTP is allowed, these clients send the selected bearer token over plaintext HTTP. Previously, their HTTP requests omitted the token.** Kiali and NetObserv already sent tokens over HTTP; they now require the explicit opt-in too.

To keep using a local HTTP Prometheus instance, for example:

```toml
require_tls = false

[toolset_configs."observability/metrics"]
prometheus_url = "http://localhost:9090"
insecure = true
```

For HTTP-only Kiali installations, including Services on port `20001`, set `[toolset_configs.kiali].insecure = true` with top-level `require_tls = false`, or expose a verified HTTPS endpoint. Otherwise HTTP status probes are blocked and Kiali tools may be missing from `tools/list`. See the [Kiali HTTP-only upgrade instructions](KIALI.md#http-only-installations).

### NetObserv discovery

Without an explicit `url`, NetObserv now builds an HTTPS Service URL by default on all clusters. On non-OpenShift clusters, `insecure = true` selects HTTP instead. On OpenShift, the generated URL stays HTTPS.

An HTTPS URL must point at a Service that serves TLS. For an HTTP-only plugin, set `insecure = true` with top-level `require_tls = false`. On OpenShift, also set `url` to the plugin's `http://` endpoint.

FlowCollector detection can fill in the Service name and port, but it cannot authorize a different namespace. The trusted namespace defaults to `netobserv`. For an installation elsewhere, set it explicitly:

```toml
[toolset_configs.netobserv]
namespace = "observability"
```

See [NetObserv configuration](NETOBSERV.md#configuration-reference) for the remaining endpoint settings.

### Redirects and URL validation

Requests must stay within the authorized origin and base path. Redirects, including same-origin HTTPS redirects, are rejected. Configure the final API endpoint directly.

Configured backend URLs containing userinfo (`user:password@host`), query strings, or fragments now fail configuration loading. Invalid ports and ambiguous paths are rejected too. Valid base paths are still supported. Query parameters belong on individual API requests, not on the configured base URL.

A configured CA file that cannot be read or parsed causes the connection to fail; the client does not continue without it.

## Unified configuration surface

Runtime configuration is a single Option model: each setting is resolved once per load from defaults, then files, then env. Provenance is logged at startup (`value (source)`). Unknown TOML keys fail the load. String option values (including string-list elements and duration strings) have surrounding whitespace stripped at load.

HTTP mode needs `port` in TOML (`--config` and/or `--config-dir`). The CLI no longer accepts runtime flags.

### Dropped CLI flags

| Dropped flag | Replacement |
|--------------|-------------|
| `--port` | `port` in TOML |
| `--bind-address` | `bind_address` |
| `--metrics-port` | `metrics_port` |
| `--log-level` | `log_level` |
| `--log-file` | `log_file` |
| `--kubeconfig` | `kubeconfig` (`$KUBECONFIG` remains client-go fallback when `kubeconfig` is empty) |
| `--list-output` | `list_output` |
| `--read-only` | `read_only` |
| `--disable-destructive` | `disable_destructive` |
| `--stateless` | `stateless` |
| `--toolsets` | `toolsets` |
| `--cluster-provider` | `cluster_provider_strategy` |
| `--disable-multi-cluster` | `cluster_provider_strategy = "disabled"` |
| `--tls-cert` / `--tls-key` | `tls_cert` / `tls_key` |
| `--require-tls` | `require_tls` |
| Hidden OAuth flags (`--require-oauth`, `--authorization-url`, …) | matching TOML keys |

CLI that remains:

| Flag | Env | Role |
|------|-----|------|
| `--version` | — | Print version |
| `--config` | `MCP_CONFIG_PATH` (ignored if the flag is set) | Main TOML path |
| `--config-dir` | — | Directory of `.toml` files (usable alone; no default) |

### Drop-in directory

`--config-dir` loads a directory of `.toml` files and can be used without `--config`. A sibling `conf.d/` next to `--config` is no longer loaded automatically. If that directory still contains `.toml` files that the old implicit lookup would have applied, the load fails and tells you to pass `--config-dir`. Relative `--config` and `--config-dir` are resolved against the working directory, independently of each other.

### Environment variables

Existing env names for runtime options are kept. Empty env is unset (does not override files). Values are applied at load, including SIGHUP — not at getter time.

| Env | TOML | Notes |
|-----|------|-------|
| `MCP_CONFIG_PATH` | — | Bootstrap only. **Renamed** from `K8S_MCP_CONFIG_PATH` (no shim) |
| `TLS_MIN_VERSION` | `tls_min_version` | |
| `TLS_CIPHER_SUITES` | `tls_cipher_suites` | Comma-separated |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `telemetry.endpoint` | |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `telemetry.protocol` | |
| `OTEL_TRACES_SAMPLER` | `telemetry.traces_sampler` | |
| `OTEL_TRACES_SAMPLER_ARG` | `telemetry.traces_sampler_arg` | |
| `OTEL_LOGS_EXPORTER` | `telemetry.logs_exporter` | |
| `OTEL_METRICS_EXPORTER` | `telemetry.metrics_exporter` | |
| `KUBE_CLIENT_QPS` | `kube_client_qps` | **New TOML key** (was env-only) |
| `KUBE_CLIENT_BURST` | `kube_client_burst` | **New TOML key** |
| `KUBECONFIG_DEBOUNCE_WINDOW_MS` | `kubeconfig_debounce_window` | **New TOML key**; env is integer ms, TOML is a Go duration |
| `CLUSTER_STATE_POLL_INTERVAL_MS` | `cluster_state_poll_interval` | **New TOML key**; env is integer ms |
| `CLUSTER_STATE_DEBOUNCE_WINDOW_MS` | `cluster_state_debounce_window` | **New TOML key**; env is integer ms |
| `WORKSPACE_POLL_INTERVAL_MS` | `workspace_poll_interval` | **New TOML key**; env is integer ms |
| `WORKSPACE_DEBOUNCE_WINDOW_MS` | `workspace_debounce_window` | **New TOML key**; env is integer ms |

No new `K8S_MCP_*` names were added for dropped flags.

### Bootstrap env rename

`K8S_MCP_CONFIG_PATH` is **renamed** to `MCP_CONFIG_PATH`. The old name is not read; there is no deprecation window and no compatibility shim. `--config` still wins when the flag is set.

Since a config is now required for http mode (`port` must be set), the container image now writes `/etc/kubernetes-mcp-server/config.toml` and points `ENV MCP_CONFIG_PATH` to it. `docker run -e MCP_CONFIG_PATH=/cfg/config.toml …` overrides the image default; an explicit `--config` still wins over the env var.

### Unknown keys

A file that contains any key not in the schema fails that load. Startup and SIGHUP exit. `toolset_configs.<name>` and `cluster_provider_configs.<name>` remain valid for registered extensions; unknown fields *inside* those blocks also fail.

Removed `sts_*` / `token_exchange_strategy` keys are rejected with a pointer to the `[token_exchange]` table (see [below](#upgrading-from-0066)).

### SIGHUP

SIGHUP re-reads files and re-applies env. A parse, unknown-key, non-reloadable, or Validate failure exits the process. Validate failures dump the rejected config first. Non-reloadable options whose resolved value would change fail the load (checked before `toolset_configs` / `cluster_provider_configs` are parsed). An invalid or changed `cluster_provider_configs` table fails the load. Surrounding whitespace on string values is stripped at load, so padding a non-reloadable path (for example `tls_cert`) is not a change.

On SIGHUP the option dump includes `changed=true` and `previous` for values that differ from the prior config.

Requires restart: listen/TLS (`port`, `bind_address`, `metrics_port`, `metrics_bind_address`, `tls_*`, `http.read_header_timeout`), `stateless`, `disable_localhost_protection`, `server_instructions`, `apps_enabled`, `kubeconfig`, `cluster_provider_strategy`, Kubernetes client QPS/burst and watcher timings, `[telemetry]`, `cluster_provider_configs`.

Reloadable: logging, `list_output`, `max_backend_response_bytes`, `max_in_flight`, `max_result_bytes`, access-control and tool filtering, toolsets/prompts/confirmation, OAuth and `[token_exchange]`, `trust_proxy_headers`, HTTP body/rate-limit settings, `toolset_configs`.

Still requires `--config` and/or `--config-dir`. Unavailable on Windows.

### Stdio and OAuth

Empty `port` (stdio) with `require_oauth = true` fails the load. OAuth is HTTP-only.

### Vectors at a glance

`—` means that vector is off. Reload `yes` means a SIGHUP that changes the value takes effect; `no` means a SIGHUP that would change the value is rejected and the process exits.

| TOML | Env | Reload |
|------|-----|--------|
| `log_level`, `log_file` | — | yes |
| `port`, `bind_address`, `metrics_port`, `metrics_bind_address`, `stateless`, `disable_localhost_protection`, `server_instructions`, `apps_enabled` | — | no |
| `list_output` | — | yes |
| `max_backend_response_bytes` | — | yes |
| `max_in_flight` | — | yes |
| `max_result_bytes` | — | yes |
| `kubeconfig`, `cluster_provider_strategy` | — | no |
| `cluster_auth_mode`, `denied_resources`, `read_only`, `disable_destructive`, `validation_enabled`, `enable_target_compatibility_tool_filters` | — | yes |
| `toolsets`, `enabled_tools`, `opt_in_tools`, `disabled_tools`, `tool_overrides`, `prompts`, `confirmation_*` | — | yes |
| `tls_cert`, `tls_key`, `require_tls` | — | no |
| `tls_min_version` | `TLS_MIN_VERSION` | no (inbound) |
| `tls_cipher_suites` | `TLS_CIPHER_SUITES` | no (inbound) |
| `http.read_header_timeout` | — | no |
| `http.max_body_bytes`, `http.rate_limit_rps`, `http.rate_limit_burst` | — | yes |
| `require_oauth`, `oauth_*`, `authorization_url`, `skip_jwt_verification`, `disable_dynamic_client_registration`, `server_url`, `certificate_authority`, `trust_proxy_headers`, `token_exchange.*` | — | yes |
| `telemetry.*` | matching `OTEL_*` | no |
| `kube_client_qps`, `kube_client_burst` | `KUBE_CLIENT_QPS`, `KUBE_CLIENT_BURST` | no |
| `kubeconfig_debounce_window`, `cluster_state_*`, `workspace_*` | matching `*_MS` | no |
| `ca_refresh_interval` | — | no |
| `toolset_configs` | — | yes |
| `cluster_provider_configs` | — | no |

### Migration examples

HTTP server that used flags:

```bash
# before
kubernetes-mcp-server --port 8080 --log-level 2 --kubeconfig ~/.kube/config --toolsets core,config,helm
```

```toml
# after: config.toml
port = "8080"
log_level = 2
kubeconfig = "/home/user/.kube/config"
toolsets = ["core", "config", "helm"]
```

```bash
kubernetes-mcp-server --config config.toml
```

Disable multi-cluster:

```toml
cluster_provider_strategy = "disabled"
```

In-cluster Deployment args should be `--config` and/or `--config-dir` pointing at mounted TOML, not `--kubeconfig` / `--cluster-provider`.

Chart `tls.enabled` writes `tls_cert` / `tls_key` into the mounted ConfigMap. Chart `extraArgs` and container `args` that still pass removed flags (`--tls-cert`, `--port`, …) fail with cobra's `unknown flag`.

## Upgrading from 0.0.66

The legacy top-level `token_exchange_strategy` and `sts_*` settings were removed and are rejected at startup. Migrate them as follows:

| Legacy setting | Replacement |
|----------------|-------------|
| `token_exchange_strategy` | `token_exchange.strategy` |
| `sts_audience` | `token_exchange.audience` |
| `sts_scopes` | `token_exchange.scopes` |
| `sts_subject_token_type` | `token_exchange.subject_token_type` |
| `sts_requested_token_type` | `token_exchange.requested_token_type` |
| `sts_client_id` | `token_exchange.client_auth.client_id` |
| `sts_client_secret` | `token_exchange.client_auth.client_secret` |
| `sts_auth_style` | `token_exchange.client_auth.method` |
| `sts_client_cert_file` | `token_exchange.client_auth.certificate_file` |
| `sts_client_key_file` | `token_exchange.client_auth.private_key_file` |
| `sts_federated_token_file` | `token_exchange.client_auth.token_file` |

Map legacy `sts_auth_style` values as follows: `params` to `client_secret_post`, `header` to `client_secret_basic`, `assertion` to `private_key_jwt`, and `federated` to `jwt_file`. Configurations that omitted `token_exchange_strategy` used the built-in STS path and should use `client_secret_basic` to preserve HTTP Basic client authentication.

## Upgrading from 0.1.z

### Target compatibility filters on by default

`experimental_enable_target_compatibility_tool_filters` is now `enable_target_compatibility_tool_filters`, and it defaults to `true`. Tools that need an API the target cluster does not have (for example `projects_list` outside OpenShift, or `pods_top` without the Metrics Server) are hidden unless you opt out with `enable_target_compatibility_tool_filters = false`. The Kiali toolset now also checks that Kiali is reachable before it registers its tools.

The old key is deprecated. It is still read for a release or two and logs a warning:

| Old key | New key | Result |
|---------|---------|--------|
| absent | absent | `true` (new default) |
| `experimental_... = true` | absent | `true` (no change needed) |
| `experimental_... = false` | absent | `false` (kept as an explicit opt-out) |
| any value | set | the new key wins |

Rename the key in your config to silence the warning.
