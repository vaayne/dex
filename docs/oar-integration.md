# OAR integration boundary

The root package `oar` is the CLI facade. Its implementation is split into subpackages:

- `oar/contract` owns the OAR 0.155.4 wire contract: record envelopes and raw events, flat event/request/response unions, control outcomes with request/response records, session capabilities and options, manual compaction semantics, and outcome helpers.
- `oar/session` owns the provider-neutral session control state machine and command wire dispatch.
- `oar/voyage` owns `oar-voyage/3` record streams and provider JSONL relay.
- `oar/runtime` defines the runtime adapter interface and registry. `oar/runtime/codex` owns Codex declarations, projections, probes, RPC, app-server runs and CLI commands. `oar/runtime/antigravity` owns Antigravity declarations, ACP projection, native ACP runs, probing, model/effort selection, login/install and quota.
- `oar/cli` owns OAR CLI process lifecycle and runtime handler dispatch. `oar/runner` discovers runtime executables and starts native runtime processes.

`oar/runner` provides fixed-executable discovery for the registered runtime adapters (`Detect`) and argument-validated process startup with verbatim args/cwd/env and stdout/stderr/exit status (`StartProcess`). `oar/voyage` provides the provider JSONL to `oar-voyage/3` relay (`Relay`). The executable must be the `LookPath` result for the named provider; other runtimes and mismatched commands are rejected.

## Engine and Runner status

`oar.StartCLI` is the public facade over `oar/cli`. The CLI dispatcher parses `run` and management commands once and sends each request to its runtime. Codex uses `oar/runtime/codex`, which drives `codex app-server --listen stdio://`; Arguments, model/effort, images and MCP server config map to the app-server RPC. Antigravity uses `oar/runtime/antigravity`, which drives `agy acp --dangerously-skip-permissions --process-per-session` over ACP v1. It initializes the connection, opens or resumes a session after confirming the saved directory through `session/list`, configures model and effort through `session/set_config_option`, relays `session/update` notifications as OAR frames, maps prompt outcomes and quota notices, and closes the native session and process tree on disposal. Both adapters relay engine-compatible OAR JSONL records and a terminal outcome, and both implement installation, models, account status, account usage, login and install commands.

`internal/engine` uses `oar.StartCLI` for local launches. `dex-agent` uses the same facade in the `spawn-once` path for remote Runners, so Codex and Antigravity run on both Local and a Machine through the Go OAR adapters. The `oar` tree stays standalone with no dependencies on `internal`. Only Codex and Antigravity are supported runtimes; other runtime IDs return an explicit error. Antigravity login emits its Google authorization URL and hands an interactive code prompt to the manual sign-in fallback.

Unsupported capabilities must return an explicit rejection (`code`/`reason`) or an original refusal reason; callers must not treat unsupported as success.

Original fixtures live under `oar/testdata/original` with provenance, and generated contract inventories under `oar/testdata/contract-exports.json` and `contract-fields.json`. Tests replay the original files; hand-written fixtures were removed.
