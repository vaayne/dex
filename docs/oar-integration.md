# OAR integration boundary

The root package `oar` is the standalone Go OAR implementation used by Dex and
`dex-agent`. It owns run argument parsing, Codex app-server launch and event
projection, process-group lifecycle, and CLI executable launch for invocations
outside the Go adaptor.

`oar/launcher.go` exposes `StartCLI`. A Codex `run` request for an `oar`
executable always uses the Go app-server adaptor (`oar/codex_appserver.go`,
`oar/codex_events.go`) and resolves `codex` from the launch environment `PATH`.
A missing `codex` fails instead of falling back to the Node OAR CLI. The adaptor
drives `codex app-server --listen stdio://` over JSONL RPC
(`initialize`/`initialized`, `thread/start` or `thread/resume`, `turn/start`)
and projects notifications into engine-compatible OAR JSONL frames plus a
terminal outcome. Instructions, model/effort, images and MCP server config
translate into `developerInstructions`, `model`, `model_reasoning_effort` and
`mcp_servers` config. Other OAR commands and runtimes still execute the
configured OAR executable on the selected host.

`internal/engine` uses `oar.StartCLI` locally. `dex-agent` uses the same
launcher in the `spawn-once` path for remote Runners. `oar` stays a standalone
root package with no `internal` dependencies. It does not keep compatibility
with the original `@botiverse/oar` contract exports or fixtures.
