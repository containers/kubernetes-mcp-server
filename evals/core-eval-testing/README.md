# Core Eval Testing

Eval configurations for running task suites across different LLM providers and agent types.

## Directory structure

Each subdirectory follows the pattern `<agent-type>-<provider>/`:

Model evaluation slots use `builtin-<model-family>-latest/` and, where configured,
`builtin-<model-family>-previous/`, with explicit model IDs in `agent.yaml`.
They share suite configs via symlinks (see [Model evaluation slots](../README.md#model-evaluation-slots)).

- `builtin-*` — uses the built-in `llm-agent` with the provider's API directly
- `acp-*` — uses the Agent Communication Protocol (ACP) with an external agent process

Each contains:
- `agent.yaml` — agent configuration (model, type)
- `eval-core.yaml` — eval config for the `core` + `config` task suites
- `eval-core-apps.yaml` (`builtin-openai` only so far) — smoke eval for the
  namespace table and Pod details Apps. Requires mcpchecker v0.0.23 or newer
  and an Apps-enabled server. Run it with:

  ```bash
  make run-server SUITE=core-apps TOOLSETS=core,config
  make run-evals SUITE=core-apps AGENT=builtin-openai
  ```

  Other agents fail with a missing eval file until their configuration is added.
  See [MCP Apps suite](../README.md#mcp-apps-suite-core-apps).
- `eval-helm.yaml` — eval config for the `helm` task suite (+ core/config)
- `eval-kubevirt.yaml` — eval config for the `kubevirt` task suite (+ core/config)
- `eval-kiali.yaml` — eval config for the `kiali` task suite (+ core/config)
- `eval-kiali-multicluster.yaml` — eval config for multicluster `kiali` tasks only (requires east/west Kind setup; see `docs/KIALI.md`)
- `eval-tekton.yaml` — eval config for the `tekton` task suite (+ core/config)
- `eval-netobserv.yaml` — eval config for the `netobserv` task suite (+ core/config)
- `eval-all.yaml` — eval config that runs all task suites
- `eval-core-readonly.yaml` (shared by the model evaluation slots) — eval config for the
  `core-readonly` suite. Proves a model can still complete real diagnostic
  workflows using only the tools exposed when the server is started with
  `read_only = true`. It selects on the `readonly: "true"` label instead of
  `suite:`, reusing the read-only-compatible tasks from `core`/`config` without
  duplicating them — see [Read-only suite](../README.md#read-only-suite-core-readonly)
  for the full pattern (including why write-blocking is verified by a Go test
  instead of an eval task). Run it with:
  ```bash
  make run-server SUITE=core-readonly TOOLSETS=core,config
  make run-evals SUITE=core-readonly
  ```

Not all agent directories have every eval file yet — `builtin-openai` is the most complete set, used by the CI workflow.

## Design decisions

- **Shared tasks**: Eval configs reference shared task definitions through globs
  and use `labelSelector` to filter by suite.
- **Shared MCP config**: All configs use `../../mcp-config.yaml` to connect to the same MCP server instance.
- **Per-suite eval files**: Separate eval files per suite (instead of one combined file) allow running suites independently and setting different assertions (e.g., `maxToolCalls`).
- **Baseline coverage**: Most per-suite eval files also include the `core` and
  `config` task sets. Focused suites such as `core-apps` and `core-readonly`
  select only their own scenarios.
