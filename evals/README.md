# Kubernetes MCP Server Evals

This directory contains the [mcpchecker](https://github.com/mcpchecker/mcpchecker)
evaluations for the **Kubernetes MCP server**. The same tasks are run against the
same MCP server using different AI agents (Claude Code, an OpenAI-compatible agent,
and others), so agents can be compared on an identical benchmark.

## Structure

```
evals/
├── README.md                       # This file
├── mcp-config.yaml                 # Shared MCP server connection (http://localhost:8080/mcp)
├── core-eval-testing/              # Agent configs and per-suite eval configs (see below)
├── results/                        # Committed eval results (baselines)
└── tasks/                          # Shared task library, grouped by suite (see tasks/README.md)
    └── <suite>/                    # core, core-apps, config, helm, argocd, kiali, kubevirt, tekton, netobserv, obs
        └── <task-name>/
            ├── <task-name>.yaml    # Task definition (prompt, verify, labels). kubevirt/tekton use task.yaml
            ├── setup.sh            # Optional pre-task cluster setup
            ├── verify.sh           # Optional post-task verification
            ├── cleanup.sh          # Optional resource cleanup
            └── artifacts/          # Optional K8s manifests
```

Tasks are grouped into suites via a `suite: <name>` label. The available suites are
`core`, `core-apps`, `config`, `helm`, `argocd`, `kiali`, `kubevirt`, `tekton`,
`netobserv`, `obs`, and `korrel8r`.

A second, orthogonal `readonly: "true"` label marks tasks that are safe to run
against a server started with `read_only = true`. It cuts across the `suite:` label
rather than replacing it — see [Read-only suite](#read-only-suite-core-readonly)
below.

## Prerequisites

- A Kubernetes cluster (kind, minikube, or any cluster) and `kubectl` configured for it
- The Kubernetes MCP server running at `http://localhost:8080/mcp` (see `make run-server`)
- `mcpchecker`: `make mcpchecker` installs it under `_output/tools/bin/`. The
  `make run-evals` target calls that path directly; to run the bare `mcpchecker …`
  commands shown below by hand, add `_output/tools/bin` to your `PATH`.
- For the **`acp-anthropic`** agent only:
  - The `claude` CLI (Claude Code) installed, on your `PATH`, and **signed in**.
    The agent runs through your existing Claude Code session, so your Claude
    subscription (or an `ANTHROPIC_API_KEY`) covers the agent and no separate key
    is needed. Run `claude` once interactively to log in if you have not already.
  - The `claude-agent-acp` adapter, which bridges mcpchecker to that `claude` CLI,
    installed with `make claude-agent-acp` (installs locally under
    `_output/tools/node_modules/`, so it needs Node.js/npm). `make run-evals`
    prepends `_output/tools/node_modules/.bin` to `PATH` automatically.

## Quickstart: run one suite locally with Claude Code (ACP)

This runs the `kubevirt` suite end to end with the `acp-anthropic` agent on a
Sonnet model, with **no OpenAI key required**. With this agent both the agent and
the LLM judge run on your Claude subscription, so every suite is keyless (see
[Eval configs](#eval-configs) below).

```bash
# 1. Build the server and install the eval tooling
make build mcpchecker claude-agent-acp

# 2. Create a cluster and point KUBECONFIG at it.
#    KUBECONFIG must be EXPORTED so both the kubernetes extension's setup steps
#    and each task's verify.sh kubectl target the same cluster.
make minikube-create-cluster MINIKUBE_PROFILE=mcp-eval-cluster
export KUBECONFIG="$PWD/_output/kubeconfig"

# 3. Install KubeVirt (only needed for the kubevirt suite).
#    This also auto-deploys the common-instancetypes (u1.small, u1.medium, ...)
#    via virt-operator, so instancetype tasks work without a separate step.
make kubevirt-install

# 4. Start the MCP server with the toolsets the suite needs
make run-server TOOLSETS=core,config,kubevirt

# 5. Run the suite. AGENT selects the agent, SUITE selects the tasks, MODEL sets
#    ANTHROPIC_MODEL for ACP agents. Add EVAL_TASK_FILTER=<name> to run one task.
make run-evals SUITE=kubevirt AGENT=acp-anthropic MODEL=sonnet

# 6. Tear down
make stop-server
make minikube-delete-cluster MINIKUBE_PROFILE=mcp-eval-cluster
```

> A bare `make minikube-create-cluster` is enough for kubevirt and most toolset suites.
> `make local-env-setup` also installs cert-manager and Keycloak, which toolset
> evals do not need (and which pull from registries that are not always reachable).

The make-target invocation in step 5 is equivalent to the underlying command:

```bash
KUBECONFIG="$PWD/_output/kubeconfig" ANTHROPIC_MODEL=sonnet mcpchecker check \
  evals/core-eval-testing/acp-anthropic/eval-kubevirt.yaml \
  --label-selector suite=kubevirt --output json
```

### Model selection

The model for the `acp-anthropic` agent is chosen with the `ANTHROPIC_MODEL`
environment variable (for example `ANTHROPIC_MODEL=sonnet`), which
`claude-agent-acp` reads as its first-priority model source. It **forces** that
model for the run, overriding whatever default your Claude Code session would
otherwise use, and it runs on your existing Claude subscription (no API key
needed). `make run-evals` sets it for you from the `MODEL` variable, so
`make run-evals ... MODEL=sonnet` is how you pin the eval to Sonnet. The same
variable also drives the judge (see [Eval configs](#eval-configs)), so agent and
judge share the model.

The `builtin-*` agents instead take their model from their `agent.yaml` plus the
`MODEL_BASE_URL` and `MODEL_KEY` environment variables.

## Running with a builtin agent

```bash
# Set your model credentials
export MODEL_BASE_URL='https://your-api-endpoint.com/v1'
export MODEL_KEY='your-api-key'

# Run the core suite with builtin-openai (this is what CI runs)
make run-evals SUITE=core AGENT=builtin-openai
# equivalently:
mcpchecker check evals/core-eval-testing/builtin-openai/eval-core.yaml --label-selector suite=core

# Or use a different builtin agent:
make run-evals SUITE=core AGENT=builtin-anthropic
make run-evals SUITE=core AGENT=builtin-google
```

Different models may pick different tools (`pods_*` or `resources_*`) for the same
task. The assertions accept either, for example `toolPattern: "(pods_.*|resources_.*)"`.

## Eval configs

`make run-evals` resolves the eval config in priority order:

1. **Per-suite override** (`evals/tasks/<suite>/<agent>/eval.yaml`) — takes
   precedence when present. No suite currently ships one; this is a hook for
   dropping in a one-off local override.
2. **Core-eval-testing** (`evals/core-eval-testing/<agent>/eval-<suite>.yaml`) —
   the canonical per-suite config for each agent, and what every suite resolves to
   today. **CI** runs `builtin-openai` here. Available agents: `builtin-openai`,
   `builtin-anthropic`, `builtin-google`, `acp-anthropic`, `acp-google` (not all
   have eval configs yet).

Each eval config's `llmJudge` references the same `agent.yaml` used by the agent
itself, so the judge reuses the agent's model and credentials — no separate judge
setup is needed.

A task is "judge-backed" when its verify phase has an `llmJudge` step —
**including the legacy `verify: contains:` short form, which is judge-evaluated
(semantic), not a literal string match.** Judge-backed task counts per suite:
`helm` 0, `core` 5, `kubevirt` 4, `tekton` 5, `config` 3, `kiali` 18. Filter
any config to one suite with `--label-selector suite=<name>`.

## Agent configuration

Agent configs live in `evals/core-eval-testing/<agent>/agent.yaml`. There are two
kinds:

**ACP agents** run through an external CLI adapter:

- **`acp-anthropic`** — uses `claude-agent-acp` (Claude Code via ACP, keyless)
- **`acp-google`** — uses `gemini --experimental-acp`

**Builtin agents** use mcpchecker's built-in LLM agent:

- **`builtin-openai`** — `openai:gpt-6-luna` (what CI runs)
- **`builtin-anthropic`** — `anthropic:claude-sonnet-4-6`
- **`builtin-google`** — `google:gemini-3.1-pro-preview`

## Model evaluation slots

The table maps requested models to provider model IDs. Each configured directory
contains an `agent.yaml` and symlinks to the shared suite configs. The agent and
judge use that directory's model.

Directory names are stable evaluation slots per model family: `latest` and,
where configured, `previous`. These are maintained selections, not provider
aliases or automatic discovery of newly released models. Each `agent.yaml`
keeps an explicit model ID so the configuration for a run remains reviewable.

When advancing a family, move the previous latest model ID and any model-specific
settings into its `previous/agent.yaml`, then update `latest/agent.yaml`
and the table below. Directory names and CI job selectors stay unchanged.
Record the repository revision and resolved model ID with results to preserve
reproducibility after a slot is updated.

| Requested model ID | AGENT | Explicit provider model ID |
| --- | --- | --- |
| `claude-sonnet-4-5-20251001` | `builtin-claude-sonnet-previous` | `anthropic:claude-sonnet-4-5-20250929` |
| `claude-sonnet-5` | `builtin-claude-sonnet-latest` | `anthropic:claude-sonnet-5` |
| `gemini-3.1-pro` | Pending GA availability | — |
| `gemini-3.8-flash` | `builtin-gemini-flash-previous` | `google:gemini-3.8-flash` |
| `gemini-4-hydrogen` | `builtin-gemini-flash-latest` | `google:gemini-4-hydrogen` |
| `gemma-4-31b` | `builtin-gemma-latest` | `openai:gemma-4-31b` (self-hosted vLLM) |
| `gpt-5.4` | `builtin-gpt-previous` | `openai:gpt-5.4-2026-03-05` |
| `gpt-5.5` | `builtin-gpt-latest` | `openai:gpt-5.5-2026-04-23` |

The GPT slots use OpenAI's dated snapshots to satisfy the pinning requirement.
Anthropic documents `claude-sonnet-4-5-20250929` as the Sonnet 4.5 snapshot and
[lists its Claude API retirement for November 30, 2026](https://platform.claude.com/docs/en/about-claude/model-deprecations).
Confirm provider access before scheduling it. Google documents only
[`gemini-3.1-pro-preview`](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-1-pro)
for Gemini 3.1 Pro. Add the GA slot when its Vertex model ID is available.

```bash
# With provider credentials set and the server running with TOOLSETS=core
make run-evals AGENT=builtin-claude-sonnet-latest SUITE=core
```

With a credential-free kubeconfig fixture, enable `TOOLSETS=core,config` and set
`EVAL_LABEL_SELECTOR=""` to run both core and config tasks. `EVAL_TASK_FILTER`
can narrow runs by task name.

Use the existing provider environment settings: `OPENAI_API_KEY` for OpenAI,
`ANTHROPIC_API_KEY` for native Anthropic, or `GEMINI_USE_VERTEX=1`,
`GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_LOCATION` and Application Default Credentials
for Vertex. Gemma uses an OpenAI-compatible vLLM endpoint (`OPENAI_BASE_URL` and
`OPENAI_API_KEY` if required); record its deployed weights revision with the run.
GPT agents enable `useResponsesApi`; use a mcpchecker version supporting that
setting. Gemma uses Chat Completions.

mcpchecker writes JSON using the shared eval name, such as
`mcpchecker-core-e2e-out.json`; its summary records the resolved model ID. Use
isolated workspaces per model/suite to avoid overwriting another run's output.
The existing Prow runner in `openshift/release` collects JSON, converts it to
JUnit, then applies pass-rate thresholds. Configure one job per model evaluation
slot/suite and ensure those jobs are ingested by Sippy.

Prow jobs must set `EVAL_CONFIG` to the model's suite YAML, for example
`evals/core-eval-testing/builtin-gpt-latest/eval-core.yaml`. The runner passes
this path directly to Make. For core jobs on live clusters, keep
`EVAL_LABEL_SELECTOR=suite=core` and set `TOOLSETS=core` to exclude the
`configuration_view` tool. Keep the result JSON with the resolved model ID
and, for self-hosted models, the weights revision.

## Filtering tasks by suite

The `--label-selector` flag (or the `SUITE` make variable) chooses which tasks run.

```bash
# core tasks (builtin-openai is the default AGENT)
make run-evals SUITE=core

# kiali tasks (needs Istio + Kiali installed; see `make setup-kiali`)
make run-evals SUITE=kiali AGENT=acp-anthropic MODEL=sonnet

# netobserv tasks (needs mock plugin or real NetObserv; see tasks/netobserv/README.md)
make run-evals SUITE=netobserv AGENT=builtin-openai

# obs tasks (needs Prometheus, Tempo, Loki + port-forwards; see tasks/obs/README.md)
make run-obs-evals

# korrel8r correlation (deploys, port-forwards and cleans up; see tasks/korrel8r/README.md)
make run-korrel8r-evals
```

If you omit `--label-selector`, the eval config's own `labelSelector` settings in
each `taskSets` entry determine which tasks run.

Note: with `AGENT=acp-anthropic` every suite is keyless (agent and judge both run
on your Claude subscription). With `builtin-*` agents the judge-backed tasks need
the provider's API key (see [Eval configs](#eval-configs)).

## Read-only suite (`core-readonly`)

Proves that a model using only the tools exposed by a server started with
`read_only=true` can still complete real read-only diagnostic workflows (log
inspection, event filtering, metrics). It reuses the read-only-compatible
tasks already in `core`/`config` via the `readonly: "true"` label (see
[Filtering tasks by suite](#filtering-tasks-by-suite) above) instead of
duplicating them into a new suite.

As a suite-level safety net, every task also asserts `toolsNotUsed` for
`resources_create_or_update|resources_delete|resources_scale|pods_delete|pods_exec|pods_run`
(see `evals/core-eval-testing/builtin-openai/eval-core-readonly.yaml`). `pods_exec`
is included even though it isn't a CRUD write tool because it's annotated
`DestructiveHint: true` in `pkg/toolsets/core/pods.go` -- depending on the pod's
entrypoint, an executed command can kill the pod.

Note this suite intentionally does **not** cover write-blocking itself:
whether `read_only=true` actually rejects a write attempt (as opposed to just
hiding write tools from the tool list) is a deterministic property of the
server, not of model behavior, so it's covered by
`TestReadOnlyBlocksWriteToolInvocation` in `pkg/mcp/mcp_tools_test.go` instead
of an eval task — see [`docs/dev/testing.md`](../docs/dev/testing.md). Using a
live LLM to verify a property that doesn't depend on the model would just add
cost and non-determinism for no extra assurance.

The MCP server **must** be started in read-only mode for this suite — its
tasks assume write tools are unavailable. With `SUITE=core-readonly`,
`run-server` defaults `READ_ONLY` to `true` and adds `read_only = true` as the
last drop-in of its generated config dir, so it overrides the `read_only = false`
in `dev/config/mcp-configs`. The suite does not check the server's mode itself,
so against a server without read-only mode it would still pass without proving
anything. Likewise, `EVAL_LABEL_SELECTOR` defaults to `readonly=true` instead of
`suite=$(SUITE)`:

```bash
make run-server SUITE=core-readonly TOOLSETS=core,config
make run-evals SUITE=core-readonly
```

`READ_ONLY=true|false` can still be passed explicitly to override the default.

The weekly mcpchecker CI workflow runs `core-readonly` with `core,config`
toolsets and `READ_ONLY=true`. It can also be selected through the workflow's
manual suite input or a maintainer's `/run-mcpchecker core-readonly` review.
Other suites retain their normal read-write server mode.

## MCP Apps suite (`core-apps`)

Requires mcpchecker v0.0.23 or newer. This smoke suite covers two
representative tools: `namespaces_list` for a table app and `pods_get` for a
resource-details app. Metrics and broader per-tool coverage can be added later;
no Metrics API or cluster addon is required for this suite.

The eval configuration currently exists only for `AGENT=builtin-openai` (the
default). Other agents, such as `AGENT=builtin-anthropic`, fail with a missing
`eval-core-apps.yaml` until an eval configuration is added for that agent.

Each task creates fixtures with `kubectl`, asks the agent to inspect them through
MCP tools, and checks its answer for fixture data. `assertions.apps` requires
each targeted tool to be called and its UI resource to be retrievable as nonempty
`text/html;profile=mcp-app`. `requirePresent: true` makes missing tools fail
instead of skipping coverage. The agent declares Apps host support using
`apps.host: true`. Resource validation does not render HTML or run JavaScript;
keep using `make browser-test` for rendering, sorting, theming, and resizing.

Start a fresh eval server when switching suites:

```bash
make stop-server
make run-server SUITE=core-apps TOOLSETS=core,config
make run-evals SUITE=core-apps
make stop-server
```

`SUITE=core-apps` defaults `READ_ONLY=true` and `APPS_ENABLED=true` for
`run-server`. Read-only mode limits the agent to inspection; setup and cleanup
create and delete fixtures separately through `kubectl`. These settings are
written to its generated eval drop-in and do not change the product defaults.
Other suites default `APPS_ENABLED=false`;
`APPS_ENABLED=true|false` can be set explicitly. Apps enablement requires a
restart: `run-evals` connects to the running server and cannot change it.
All tasks in the suite share that server. Setup and cleanup use your kubeconfig
and manage only their labeled `mcp-apps-*` fixture namespaces.

The weekly CI matrix includes this suite. It can also be selected manually or
through a maintainer review containing `/run-mcpchecker core-apps`.
It runs separately from `all`, whose server retains Apps-disabled defaults.
See [the task documentation](tasks/core-apps/readme.md) for coverage details.

## Versions

`make mcpchecker` installs `mcpchecker@latest`. CI runs the same binary version:
`.github/workflows/mcpchecker.yaml` calls `mcpchecker-action` (currently pinned at
`v0.0.23`) with `mcpchecker-version: latest`. If you need to reproduce CI exactly,
pin the binary with `make mcpchecker MCPCHECKER_VERSION=<version>`.

The Make target installs only when the binary is absent. To upgrade an existing
repo-local installation for Apps assertions:

```bash
GOBIN="$PWD/_output/tools/bin" go install github.com/mcpchecker/mcpchecker/cmd/mcpchecker@v0.0.23
```

`make claude-agent-acp` likewise installs `@agentclientprotocol/claude-agent-acp@latest`;
pin it with `make claude-agent-acp CLAUDE_AGENT_ACP_VERSION=<version>` for local
reproducibility. CI never installs the adapter (it runs `builtin-openai`), so this
knob is purely local.

## Expected results

A successful run reports tasks passed, assertions passed (the expected tools were
called), and verification passed (the cluster ends in the expected state). Results
are written to `mcpchecker-<eval-name>-out.json`.
