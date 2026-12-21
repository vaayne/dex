# OAR integration boundary

The root package `oar` is the CLI facade. Its implementation is split into subpackages:

- `oar/contract` owns the OAR 0.155.4 wire contract: record envelopes and raw events, flat event/request/response unions, control outcomes with request/response records, session capabilities and options, manual compaction semantics, and outcome helpers.
- `oar/session` owns the provider-neutral session control state machine and command wire dispatch.
- `oar/voyage` owns `oar-voyage/3` record streams and provider JSONL relay.
- `oar/runtime` defines the runtime adapter interface and registry. `oar/runtime/codex` owns Codex declarations, projections, probes, RPC, app-server runs and CLI commands. `oar/runtime/agy` owns Antigravity declarations and ACP projection.
- `oar/cli` owns OAR CLI process lifecycle and runtime handler dispatch. `oar/runner` discovers runtime executables and starts native runtime processes.

`oar/runner` provides fixed-executable discovery for the registered runtime adapters (`Detect`) and argument-validated process startup with verbatim args/cwd/env and stdout/stderr/exit status (`StartProcess`). `oar/voyage` provides the provider JSONL to `oar-voyage/3` relay (`Relay`). The executable must be the `LookPath` result for the named provider; other runtimes and mismatched commands are rejected.

## Engine and Runner status

`oar.StartCLI` is the public facade over `oar/cli`. The CLI dispatcher sends an `oar` invocation to the registered runtime handler. A Codex `run` request uses `oar/runtime/codex`, which parses arguments with `codex.ParseRunArgs` and drives `codex app-server --listen stdio://` through `oar/runtime/codex/appserver.go` when `codex` is on the launch environment `PATH`. Requests are the app-server's plain JSONL RPC frames (`initialize`/`initialized`, `thread/start` or `thread/resume`, `turn/start`); notifications are folded with `codex.ProjectionState` and relayed live as engine-compatible OAR JSONL frames plus a terminal outcome. Instructions, model/effort, images and MCP server config from the OAR CLI arguments are translated into `developerInstructions`, `model`, `model_reasoning_effort` and `mcp_servers` config. An unsupported runtime or a missing runtime executable returns an explicit error.

`internal/engine` uses `oar.StartCLI` for local launches. `dex-agent` uses the same facade in the `spawn-once` path for remote Runners, so Codex runs on both Local and a Machine use the Go OAR adaptor. The `oar` tree stays standalone with no dependencies on `internal`.

Still on the Node OAR CLI: Agy runs and installation/models/account probes. An earlier change passed OAR CLI arguments to native `codex`/`agy` automatically; `TestEngineNeverHandsOARArgsToNativeProvider` pins that no native provider is started with OAR CLI arguments unless the Go Codex adaptor is selected.

Unsupported capabilities must return an explicit rejection (`code`/`reason`) or an original refusal reason; callers must not treat unsupported as success.

Original fixtures live under `oar/testdata/original` with provenance, and generated contract inventories under `oar/testdata/contract-exports.json` and `contract-fields.json`. Tests replay the original files; hand-written fixtures were removed.
