# OAR integration boundary

The root package `oar` owns the OAR 0.155.4 wire contract: record envelopes and raw events, flat event/request/response unions, control outcomes with request/response records, session capabilities and options, manual compaction semantics, provider declarations and the Codex/ACP provider projections.

`oar/runner.go` provides fixed-executable discovery for `codex` and `agy` (`Detect`), argument-validated process startup with verbatim args/cwd/env and stdout/stderr/exit status (`StartProcess`), and provider JSONL to `oar-voyage/3` relay (`Relay`). The executable must be the `LookPath` result for the named provider; other runtimes and mismatched commands are rejected.

## Engine status

`internal/engine` still starts the configured OAR CLI for OAR providers (locally and on remote Runners). An earlier change passed OAR CLI arguments (`run --json ...`) to native `codex`/`agy` binaries, which native CLIs reject; that path was removed. `TestEngineNeverHandsOARArgsToNativeProvider` pins that a native provider on `PATH` is never started with OAR CLI arguments.

Cutting the engine over to Go OAR requires a Go implementation of the OAR CLI `run` flow (native provider argument construction, MCP/instructions/images translation, live record relay, cancel and resume) and a remote strategy. That work is not part of this commit.

Unsupported capabilities must return an explicit rejection (`code`/`reason`) or an original refusal reason; callers must not treat unsupported as success.

Original fixtures live under `oar/testdata/original` with provenance, and generated contract inventories under `oar/testdata/contract-exports.json` and `contract-fields.json`. Tests replay the original files; hand-written fixtures were removed.
