# oar-acp

Standalone ACP (v2) stdio adapter over `@botiverse/oar`.

`oar-acp` runs as an external CLI on a target Runner. It is not embedded in `cmd/dex` or `cmd/dex-agent`.

## Requirements

- Node.js 24 or newer on the target Runner.
- Bun 1.4.3 (managed by `mise.toml`) for installing dependencies, building, and testing.
- The underlying native agent CLI installed and logged in on the target Runner's `PATH`.

## Install and build

From the repository root:

```sh
cd packages/oar-acp
bun install --frozen-lockfile
```

Run typecheck, build, and tests via mise:

```sh
mise run oar-acp
```

You can also run a single step:

```sh
mise run oar-acp typecheck
mise run oar-acp build
mise run oar-acp test
```

The build writes the executable bundle to `packages/oar-acp/dist/cli.js`.

## Configure in Dex

Register each runtime as a separate custom ACP CLI provider in **Settings → Providers → Add custom CLI**:

- **Command**: `/path/to/packages/oar-acp/dist/cli.js` (or `oar-acp` if linked on `PATH`)
- **Arguments**: `<runtime>` (for example `codex`, `claude`, `cursor`, or `pi`)

`oar-acp` passes `<runtime>` straight to the OAR runtime registry without vendor-specific branches.

## Security boundaries

- **Single mode (`Full access`)**: OAR does not support interactive host tool approval. `oar-acp` exposes only `Full access` (no native tool approval prompts).
- **Codex sandbox difference**: OAR runs Codex with `approvalPolicy: never` and `sandbox_mode="danger-full-access"` (no sandbox), unlike `codex-acp` (`workspace-write`). Keep OAR opt-in.
- **Dex MCP approvals stay intact**: Dex enforces MCP tool approvals on the Dex server side, independent of OAR.
- **Bot delegation**: Once registered, a Bot can select an OAR provider for child sessions via `session_new`.

## Operational notes and known limits

- **Session alias persistence for cross-process resume**: When `session/set_config_option` reopens a session and the underlying runtime assigns a new native session ID, `oar-acp` atomically writes the `acpSessionId -> nativeSessionId` mapping to `${XDG_STATE_HOME:-~/.local/state}/oar-acp/session-aliases.json` so a later process can resolve the session on `session/resume`.
- **Upgrading OAR does not upgrade native CLIs**: Updating `@botiverse/oar` or `oar-acp` only updates the adapter layer. You must install and upgrade native CLIs on each Runner's `PATH` separately. `oar-acp` never auto-installs or upgrades software.
- **Graceful stop on macOS Machines**: Dex's 3-second `waitid` graceful stop (`internal/acpproc/process_linux.go`) applies on Linux only. macOS Machines keep the 250 ms wait (`internal/acpproc/process_other.go`), so graceful OAR `dispose()` wait is not active on macOS.
- **Hard `SIGKILL` to the adapter group (Scenario 4)**: OAR spawns runtime processes in their own process group. If the adapter process group receives an immediate `SIGKILL` (without stdin EOF), child cleanup depends on how the native CLI reacts to pipe closure. Residual runtime processes can outlive the kill.

For full Dex setup, compatibility, and rollback guidance, see [docs/oar-acp.md](../../docs/oar-acp.md).
