# OAR integration boundary

The root package `oar` owns the OAR 0.155.4 wire contract: record envelopes and raw events, flat event/request/response unions, control outcomes with request/response records, session capabilities and options, manual compaction semantics, provider declarations and the Codex/ACP provider projections.

`oar/runner.go` provides fixed-executable discovery for `codex` and `agy` (`Detect`), argument-validated process startup with verbatim args/cwd/env and stdout/stderr/exit status (`StartProcess`), and provider JSONL to `oar-voyage/3` relay (`Relay`). The executable must be the `LookPath` result for the named provider; other runtimes and mismatched commands are rejected.

## Engine and Runner status

`oar.StartCLI` owns the OAR CLI launcher and process lifecycle. A Codex `run` request for a resolved `oar` executable uses the Go app-server adaptor (`oar/codex_appserver.go`) when `codex` is on the launch environment `PATH`. It parses the run arguments with `oar.ParseRunArgs` and drives `codex app-server --listen stdio://`. Requests are the app-server's plain JSONL RPC frames (`initialize`/`initialized`, `thread/start` or `thread/resume`, `turn/start`); notifications are folded with `CodexProjectionState` and relayed live as engine-compatible OAR JSONL frames plus a terminal outcome. Instructions, model/effort, images and MCP server config from the OAR CLI arguments are translated into `developerInstructions`, `model`, `model_reasoning_effort` and `mcp_servers` config. Other invocations and adaptor start failures use the configured OAR executable.

`internal/engine` uses `oar.StartCLI` for local launches. `dex-agent` uses the same launcher in the `spawn-once` path for remote Runners, so Codex runs on both Local and a Machine use the Go OAR adaptor. `oar` stays a standalone root package with no `internal` dependencies.

Still on the Node OAR CLI: Agy runs and installation/models/account probes. An earlier change passed OAR CLI arguments to native `codex`/`agy` automatically; `TestEngineNeverHandsOARArgsToNativeProvider` pins that no native provider is started with OAR CLI arguments unless the Go Codex adaptor is selected.

Unsupported capabilities must return an explicit rejection (`code`/`reason`) or an original refusal reason; callers must not treat unsupported as success.

Original fixtures live under `oar/testdata/original` with provenance, and generated contract inventories under `oar/testdata/contract-exports.json` and `contract-fields.json`. Tests replay the original files; hand-written fixtures were removed.
