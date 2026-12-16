# Connect OAR runtimes through `oar-acp`

`oar-acp` is an optional, standalone ACP (v2) stdio adapter over `@botiverse/oar`. It lets Dex run OAR-backed agent runtimes while Dex keeps control of Runners, session transcripts, Dex MCP tool scoping, and server-side approvals.

Source code lives in [packages/oar-acp](../packages/oar-acp/README.md). `oar-acp` is not embedded in `cmd/dex` or `cmd/dex-agent`.

## Prerequisites

Install these components on each Runner that will run OAR sessions:

- Node.js 24 or newer on `PATH`.
- The built `oar-acp` CLI (`packages/oar-acp/dist/cli.js`) and its `@botiverse/oar` dependency.
- Each target native agent CLI installed and logged in on the Runner's `PATH`.

> **Upgrading OAR does not upgrade native CLIs.** Updating `@botiverse/oar` or `oar-acp` changes only the adapter. Install and upgrade native CLIs on each Runner separately. `oar-acp` never installs or upgrades software automatically.

## Build and register in Dex

1. Install dependencies and build the adapter from the repository root:

   ```sh
   cd packages/oar-acp && bun install --frozen-lockfile && cd -
   mise run oar-acp
   ```

2. Open Dex **Settings → Providers → Add custom CLI**.
3. Register one provider per OAR runtime:
   - **Command**: path to `packages/oar-acp/dist/cli.js` (or `oar-acp` if linked on `PATH`)
   - **Arguments**: `<runtime>` (for example `codex`, `claude`, `cursor`, or `pi`)
4. Save and run the provider check to discover available models and reasoning effort levels.

`oar-acp` forwards `<runtime>` directly to the OAR runtime registry without vendor-specific code branches.

## Security boundaries and opt-in rules

OAR runs underlying runtimes without interactive host tool approval. Follow these boundaries:

- **Single mode (`Full access`)**: `oar-acp` exposes only `Full access` (no native tool approval prompts).
- **Codex sandbox gap**: OAR runs Codex with `approvalPolicy: never` and `sandbox_mode="danger-full-access"` (no sandbox), whereas `codex-acp` uses `workspace-write`.
- **Dex MCP approvals remain enforced**: Dex evaluates MCP tool grants on the Dex server (`internal/engine/acp_mcp.go`), independent of OAR. Denied MCP tool calls produce no file writes or side effects.
- **Opt-in only**: Keep OAR providers opt-in until Codex reaches sandbox parity. Do not switch default providers, migrate existing sessions, or remove existing ACP adapters.
- **Bot delegation**: Once registered, a Bot can select an OAR provider for child sessions via `session_new`, at the same trust tier as existing full-access providers.

## Local and remote Runners

- **Local Runner**: `oar-acp` runs under the Dex host account and uses its `PATH`, native CLI logins, and project directories.
- **Outbound Machine (remote Runner)**: Install Node 24+, `oar-acp`, and the native CLIs on the remote machine under the account that runs `dex-agent` (see [Connect a remote machine](remote-machines.md)). Sessions use the remote machine's login state and workspace. `dex-agent` shares the same `internal/acpproc` lifecycle logic as the local Runner.

## Compatibility and rollback

- Existing ACP providers (`codex-acp`, `claude-agent-acp`, and others) remain unchanged and continue to open and resume their historical sessions.
- To roll back, disable or remove the OAR custom CLI provider in **Settings → Providers**. Existing ACP providers continue working without changes.
- Switching between an OAR provider and another ACP provider uses Dex's normal context handoff. Native `sessionId` values are not interchangeable across adapters.

## Capability matrix

### Test environments and versions

- **Adapter stack**: Node `v24.14.1` (mise `v26.11.1`), `@botiverse/oar@0.155.1`, `bun@1.4.3`.
- **Local Runner (`Netcup (dex-agent)`, Linux x86_64)**: `claude 2.1.348`, `pi 1.10.0`, `codex-cli 0.178.0`.
- **Remote Outbound Machine (`MacBook (dex-agent)`, Darwin arm64)**: `codex-cli 0.166.0`, `node v24.14.1`.

### Runtime verification summary

| Runtime                                          | Runner                                                                          | Verified (pass)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 | Unsupported upstream                                                                                                                                                                             | Unverified environment gaps                                                                                                                                                                                                  |
| ------------------------------------------------ | ------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Pi** (4th runtime, `tokenflux/deepseek-flash`) | Local Runner (`Netcup`)                                                         | **6/6 pass**: model/effort discovery (17 models, 7 effort levels, single `Full access` mode); first-turn streaming text deltas; `session/set_config_option` model switch; local MCP allow (writes) and deny (no writes); `session/cancel` (`cancelled`); cross-process `session/resume` remembering `OMEGA-7391` with `sawIdle=true` and 0 replayed history; B3 cleanup (S1 `34ms`/total `46ms`, S2 `26ms`/total `38ms`, S4 `11ms`, 0 residual processes). Frozen snapshot `sha256sum` unchanged before and after; exact `rg` vendor-branch check hits `0`.                                                                                                                                                                                                                                                                                                                                                                                                                     | None.                                                                                                                                                                                            | None.                                                                                                                                                                                                                        |
| **Codex**                                        | Local (`Netcup`, `codex-cli 0.178.0`) & Remote (`MacBook`, `codex-cli 0.166.0`) | **Local (`Netcup`) 6/6 pass**: model/effort discovery (9 models, default `gpt-6.3-astra`, 7 effort levels, single `Full access` mode); first-turn streaming text (`READY`, `allHaveMessageId=true`, `end_turn`); local MCP allow (writes `allowed.txt`, `completed`) and deny (`failed`, `denied.txt` not written); `session/cancel` (`cancelled`, no file written); cross-process `session/resume` (`sawIdle=true`, 0 replayed history, remembered `OMEGA-7391`); B3 cleanup (S1 `84ms`/total `95ms`, S2 `95ms`/total `107ms`, S4 `13ms`, 0 residual adapter/app-server processes). **Remote (`MacBook`, Darwin arm64)**: model/effort discovery (9 models, 6 effort levels), `session/new`, cross-process `session/resume` handshake (`sawIdle=true`, 0 replay), `session/cancel` (`cancelled`), B3 cleanup (S1 `77ms`/total `107ms`, S2 `72ms`/total `106ms`, 0 residual processes); confirmed underlying launch as `codex app-server -c sandbox_mode="danger-full-access"`. | Sandbox parity (OAR runs Codex with `sandbox_mode="danger-full-access"`).                                                                                                                        | Remote Runner (`MacBook`) ChatGPT access token refresh failed (`Your access token could not be refreshed`), so live inference on the remote Runner remains pending re-login; local Runner (`Netcup`) passed all 6 scenarios. |
| **Claude Code**                                  | Local Runner (`Netcup`, `claude 2.1.348`)                                       | Model/effort discovery (14 models, 5 effort levels, single `Full access` mode); MCP config injection; cross-process `session/resume` handshake (`sawIdle=true`, 0 replay); B3 process cleanup (S1 `704–727ms`/total `718–738ms`, S2 `663–682ms`/total `674–697ms`, S4 self-exit `470–471ms` after `SIGKILL`, 0 residual processes; these timings drove the Linux 3-second `waitid` fix).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | None.                                                                                                                                                                                            | Pro subscription hit its 5-hour quota cap; streaming inference text, live MCP tool execution, and mid-turn cancellation remain pending quota reset.                                                                          |
| **Cursor**                                       | N/A                                                                             | `oar-acp cursor` cleanly returns `-32001` without auto-install. `refusedSessionOptions` hiding `systemPrompt` and triggering Dex's prepend fallback is covered by unit tests in `packages/oar-acp/test/server.test.ts`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | `@botiverse/oar@0.155.1` `defaultRuntimes` (15 runtimes) does not include `cursor` (OAR exports `createCursorRuntime` separately and requires the host to import `@cursor/sdk` and register it). | Cursor CLI is not installed on any available Runner.                                                                                                                                                                         |

### Existing ACP compatibility and rollback evidence

- Existing `internal/engine` ACP tests pass (`41/41`) and `internal/acpproc` tests pass (`9/9`).
- No database tables, HTTP/OpenAPI contracts, Web/Native UI, or default ACP providers were changed.

## Process cleanup (B3) and known limits

OAR spawns underlying runtime processes in their own process group, outside Dex's adapter process group.

- **Linux graceful stop (`internal/acpproc/process_linux.go`)**: On normal turn completion, `Stop`, or idle timeout, Dex closes stdin and watches the adapter leader via `waitid(P_PID, pid, ..., WEXITED|WNOWAIT)` for up to 3 seconds without reaping it before `SIGKILL`. This gives `oar-acp` time to run OAR `dispose()` on stdin EOF (measured at `663–727 ms` for Claude Code, `84–95 ms` for Codex, and `26–34 ms` for Pi) and return as soon as the leader exits. On timeout or context cancellation, Dex sends `SIGKILL` to the adapter group before reaping.
- **macOS Machines (`internal/acpproc/process_other.go`)**: Non-Linux platforms keep the original 250 ms wait. The 3-second B3 graceful wait is not active on macOS Machines.
- **Immediate `SIGKILL` to the adapter group (Scenario 4)**: If the adapter process group is killed directly with `SIGKILL` without receiving stdin EOF, `oar-acp` cannot run `dispose()`. Cleanup of detached runtime processes depends on how each native CLI handles closed pipes, and residual processes can remain.
