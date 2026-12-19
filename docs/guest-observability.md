# Guest Log Investigation

Kubernetes MCP Server supports investigating Linux and Windows
virtual machine guest failures using the existing `observability/logs`
toolset and the `guest-log-investigation` MCP prompt.

No separate guest-observability toolset is required.

The Loki tools retrieve telemetry. The MCP prompt provides
investigation guidance, including missing-label fallback searches
and evidence-based VM attribution.

## Evaluation reproducibility

The guest-observability evaluation suite contains six Windows Event 129
scenarios covering complete telemetry labels and missing namespace,
VM name, OS, source, or all identity/provenance labels.

The focused evaluation definition is located at
`evals/core-eval-testing/builtin-openai/eval-guest-observability.yaml`.
It uses the existing generic Loki tools and the repository's configured
MCPChecker agent and LLM judge. It does not require a separate
guest-observability toolset.

Evaluation results depend on the selected agent, model, Loki test
environment, and MCPChecker version. The local GPT-5.4 validation used
an MCPChecker ACP agent with a diagnostic tool-permission-title
workaround. That workaround is not part of Kubernetes MCP Server.

For reproducible comparisons, record the agent and judge models,
MCPChecker version, investigation prompt version, and evaluation
results. Missing-label scenarios must distinguish observed incident
evidence from verified VM and namespace attribution.

## Prerequisites

- A reachable Loki backend containing Linux or Windows guest logs.
- Kubernetes MCP Server configured to access the Loki backend.
- Appropriate authorization for the selected Loki endpoint.
- An MCP client capable of invoking the generic Loki tools.

The server does not deploy Loki or guest telemetry collectors.

## Configuration

Enable the existing Loki toolset:

```toml
toolsets = ["observability/logs"]

[toolset_configs."observability/logs"]
auth_mode = "header"
loki_url = "http://127.0.0.1:3100"
```

Replace the example URL with your actual Loki endpoint.

Supported configuration options:

| Option | Description |
|--------|-------------|
| `auth_mode` | `header` (default) or `kubeconfig` |
| `loki_url` | Explicit Loki API endpoint |
| `use_route` | OpenShift Route-based Loki discovery |
| `insecure` | Compatibility field; insecure TLS is rejected |

The Loki endpoint must be reachable and appropriately secured.
Use trusted TLS certificates for HTTPS deployments.

## Available Loki tools

The `observability/logs` toolset provides:

| Tool | Purpose |
|------|---------|
| `loki_list_instances` | Discover Loki instances |
| `loki_label_names` | Discover available label names |
| `loki_label_values` | Inspect values for a label |
| `loki_query_range` | Execute bounded LogQL range queries |

These tools are generic Loki APIs, not VM-specific APIs.

## MCP investigation prompt

The toolset also registers the `guest-log-investigation` prompt.

The prompt provides guidance for:

- Discovering Loki instances and telemetry labels.
- Investigating Linux and Windows guest failures.
- Searching for Windows storage resets such as Event ID 129.
- Broadening restrictive queries when labels are missing.
- Separating incident discovery from VM attribution.
- Explicitly reporting missing telemetry labels.
- Avoiding unsupported conclusions about affected VMs.

Clients can retrieve the prompt through MCP `prompts/get`.

Optional prompt arguments:

| Argument | Description |
|----------|-------------|
| `namespace` | Namespace being investigated |
| `issue` | Guest failure or symptom |

MCP prompts are not automatically used by every client.
The client must retrieve or otherwise incorporate the guidance.

## Guest telemetry labels

Guest telemetry commonly includes:

| Label | Purpose |
|-------|---------|
| `namespace` | Kubernetes namespace associated with the VM |
| `vm_name` | VirtualMachine name |
| `os` | Guest operating system classification |
| `source` | Guest telemetry source |
| `collector` | Optional collector identity |

A label appearing in Loki label discovery does not guarantee
that every log stream contains that label.

The investigation must inspect labels on the matching incident
stream rather than assuming a fixed label schema.

## Windows Event 129 investigation

Start with a bounded query:

```logql
{namespace="production-vms",os="windows"} |~ "(?i)(EventID.?129|storport|Reset to device)"
```

If the query returns no relevant evidence, check whether a
restrictive label matcher is excluding incomplete streams.

For example, retry without the OS matcher:

```logql
{namespace="production-vms"} |~ "(?i)(EventID.?129|storport|Reset to device)"
```

If namespace is missing, another available classification label
may help locate the event:

```logql
{source="windows_eventlog"} |~ "(?i)(EventID.?129|storport|Reset to device)"
```

Keep time windows and result limits bounded.

Do not assume that removing a namespace matcher establishes
the event's namespace identity.

## Missing-label attribution

A matching Event 129 log confirms that storage-reset evidence
was observed. It does not automatically identify the affected VM.

For each matching incident stream, distinguish:

1. Confirmed incident evidence.
2. Directly observed namespace and VM identity labels.
3. Missing identity and classification labels.
4. Independently verified correlations.
5. Remaining uncertainty.

If `vm_name` is missing, do not infer the affected VM from
unrelated streams or suggestive VM names.

If `namespace` is missing, a directly observed `vm_name` may
be reported, but the event must not be attributed to the
requested namespace without independent evidence.

Missing `os` or `source` affects classification or provenance,
but does not automatically invalidate VM identity when both
`namespace` and `vm_name` are directly available.

A `source="windows_eventlog"` label can support Windows
provenance without implying that `os="windows"` was present.

## Linux guest investigations

The same tools support investigation of:

- Kernel I/O errors.
- Filesystem errors.
- Block-device resets.
- Guest application failures.
- Other guest-level symptoms not visible through infrastructure
  health metrics alone.

Adapt event filters and label selectors to the investigation.

## Evaluation coverage

The repository includes six Windows Event 129 scenarios:

- Complete telemetry labels.
- Missing `vm_name`.
- Missing `namespace`.
- Missing `os`.
- Missing `source`.
- Missing all standard identity and classification labels.

The evaluations test event discovery and safe attribution.

The presence of evaluation fixtures does not imply that every
agent or model passes every scenario.

## Troubleshooting

If no logs are returned, verify:

- Loki connectivity and authentication.
- Query time range and result limits.
- LogQL expression.
- Available label names and values.
- Whether restrictive selectors exclude incomplete streams.

If an incident is discovered but attribution remains uncertain,
report the evidence and missing identity information separately.

See the [Configuration Reference](configuration.md) for additional
server configuration details.
