# Changelog

All notable changes to `dex` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [v0.21.0-rc.9] - 2026-12-08

This candidate covers changes since `v0.21.0-rc.8`.

### Added

- **Custom MCP tools and meta-tools in ACP**: Consolidate the ACP `dex` MCP server into three meta-tools (`tool_search`, `call_tool`, and `codemode`) that expose session-scoped Dex platform tools and Dex-loaded custom user MCP tools (Bot-scoped and shared, stdio, HTTP, and HTTP with OAuth). Preserve `ToolGate` approvals, Vault and OAuth secret masking before QuickJS execution, image results via `call_tool`, `call_tool` unwrapping in permission cards and transcript items, and a 4 MiB ACP MCP request limit (#544).
- **MCP OAuth in native apps**: Authorize Bot-scoped and shared MCP servers through system authentication sessions (`ASWebAuthenticationSession` on macOS and iOS, Chrome Custom Tabs on Android) in both remote and local workspaces, using an ephemeral `127.0.0.1` loopback relay only while local OAuth runs (#542).

### Changed

- **Transcript rendering**: Upgrade Web transcript rendering for tool calls, thinking traces, and stream updates (#540).
- **Native shell**: Upgrade NSGo to v0.5.0 for native authentication sessions (#538).
- **ACP cleanup**: Simplify internal ACP implementation and remove unused code (#536).

### Removed

- **`deliver_file` tool**: Retire the legacy `deliver_file` tool in favor of `notify_user` (#540).

## [v0.21.0-rc.8] - 2026-12-08

This candidate covers changes since `v0.21.0-rc.7`.

### Added

- **Live CLI approvals and forms**: Answer ACP permission requests and form or URL prompts directly in an active Web turn without ending the turn. Background, Automation, child, and non-Web turns keep their immediate behavior (#526).
- **Memory and Skill tools for CLIs**: ACP sessions can read and edit Bot memory and Skills through Dex MCP tools. Skill changes sync to the CLI's Runner, and memory and Skill changes commit to Git when the turn ends (#527).
- **Dex tools in Desktop local workspaces**: The Desktop app exposes a loopback-only MCP bridge (`127.0.0.1`) so local ACP CLIs can call Dex tools in local workspaces. Mobile apps do not open a listener (#528).
- **CLI tool diffs, plans, and native images**: ACP tool calls show their tool kind, file paths, structured diffs, and plan updates in the Web transcript. Attached PNG, JPEG, GIF, and WebP images are sent as native ACP image blocks (up to 8 MiB per image and 16 MiB per prompt) when the CLI supports them, with staged file paths as a fallback (#525).
- **Safe Retry for failed CLI turns**: Web shows a manual Retry button on the latest failed ACP turn when the failure happened before the CLI started work (#523).

### Changed

- **ACP v2 capabilities and persistence**: Negotiate standard ACP v2 session capabilities with v1 fallback, apply mid-turn model and mode updates, and save CLI protocol version, usage, slash commands, and instruction hashes across restarts (#521).
- **Shared Dex rules and Bot instructions**: ACP sessions receive Bot instructions and the shared Dex system prompt rules, plus dynamic routing notes for the MCP tools granted to that turn. Antigravity (`agy`) receives the system prompt through its ACP v1 append capability (#521, #532, #534).
- **Web Steer for ACP v2**: Unlock composer Steer for all ACP v2 sessions, decode compaction and structured state updates, and keep queued turns in order (#523).
- **Transcript and CLI child cards**: Completed child turns that already have a card no longer add a separate completion line. Silent tool-only traces show their source in the folded summary. CLI calls to `session_new`, `session_fork`, and `session_send` show child cards immediately and use standard Dex tool labels (#522).

## [v0.21.0-rc.7] - 2026-12-07

This candidate covers changes since `v0.21.0-rc.6`.

### Added

- **Steer a CLI turn**: In Web, a Steer message can join an active ACP v2 turn, such as a Claude Code turn. The CLI process continues. Other CLIs keep the message in the queue. Claude can move a running command to the background when it gets the message (#520).
- **Files in CLI sessions**: Attach images and other files to messages for an ACP CLI. The CLI reads them with its own tools. A Machine accepts files up to 16 MiB (#516).
- **CLI usage and slash commands**: The composer shows the context use and cost that the CLI reports. Type `/` to see the CLI commands with the Dex commands. Commands can appear after the first turn (#515).
- **Dex tools on Machines**: An ACP CLI on an Outbound Machine can use the Dex tools. The Machine needs the `dex-agent` from this release (#514).
- **More ACP CLIs**: Add presets for more CLIs, startup arguments, ACP v1 `session/load`, and optional approval of permission requests. The new presets are not tested through Dex (#512).

### Changed

- **Long CLI turns**: An active ACP turn has no total time limit. Dex stops the CLI after 30 minutes without output. After Stop, a failure, or a restart, the next message resumes the same CLI session when possible. After the upgrade, each existing CLI session is replaced once and gets the earlier conversation as context, up to 64 KiB (#513).
- **CLI Runner**: Each CLI provider runs on one Runner, which you cannot change after you save the provider. The Session can use a different Runner. Remove the CLI providers of a Machine before you remove the Machine (#512).
- **CLI errors**: Separate messages tell you that the CLI reached the idle limit or returned an error. Check the project before you send a new message (#517).
- **Transcript**: Closed tool groups stay compact. A background process that exits normally no longer adds a separate marker (#518, #519).
- **Release candidates**: The server is available before the Mac and Android apps, which can appear some minutes later (#511).

## [v0.21.0-rc.6] - 2026-12-06

This candidate covers changes since `v0.21.0-rc.5`.

### Added

- **Dex tools in local ACP CLIs**: A local ACP CLI gets a per-turn `dex` MCP server with about 30 Dex tools, such as Task, session, Bot, automation, process, and Monitor tools. Results are masked with the Bot's vault. Remote Runners do not get these tools yet (#500, #503).
- **Wake-ups in local ACP sessions**: Local ACP sessions receive wake-ups and child session results, and can delegate and start background work through Dex tools. Local Claude sessions no longer get the Claude built-in tools that conflict with Dex (#506).
- **Antigravity**: Use Antigravity (`agy`) as a Local CLI provider. Dex accepts ACP v1 for this CLI. Other CLIs still need ACP v2 (#499).
- **Live Activity**: The Bot header shows running and stalled background sessions and opens them from a list (#504, #505).
- **Board shortcuts**: On desktop, press `J` or `K` to move between Tasks and `N` to add a Task (#510).

### Changed

- **Switch models in one session**: Switch the ACP model, mode, or provider, or switch between ACP and API models, without a new session. A new CLI session gets the earlier conversation as context. If the CLI does not offer the selected model or mode, the turn fails before it starts (#498).
- **Teapot Precision**: The accent color is now kiln terracotta in the Web UI and the native apps. Chat, tool, Board, and dialog styles use one design system. On phones, dialogs open as sheets. Board can batch selected Automation results (#502, #507, #508).
- **Navigation**: The sidebar lists only Bots, with Board at the top. Tablets show an icon rail and phones show four tabs in the Web UI (#504, #505).

### Fixed

- **Mobile Settings**: Center the Settings list on wide screens (#495).
- **Monitors**: A successful terminal Monitor check no longer adds a separate heading to the transcript (#495).

## [v0.21.0-rc.5] - 2026-12-04

This candidate covers changes since `v0.21.0-rc.4`.

### Fixed

- **Native workspace recovery**: Retry a saved server without changing its address or clearing sign-in data. A short interruption keeps an open page and its draft. Setup opens only when needed or when you choose **Switch Workspace** (#494).
- **Web assets**: Reuse hashed build files when a page reopens. Android uses its default HTTP cache policy, and HTML still checks for updates (#494).
- **Native attachments**: Choose files from the composer in the macOS and Android WebViews. Improve iOS file-input handling.
- **Quick Ask**: Keep unsent text when the macOS panel loses focus. Clear a draft after its send is confirmed.
- **Task tools**: Explain how to retry denied Task creation from a new user message (#493).

### Changed

- **Child sessions**: Group progress and results in one transcript card (#487).
- **Native navigation**: Add a resizable icon rail on desktop. Increase mobile touch targets and let Android Back close open composer and detail popovers first.
- **MCP presets**: Add product icons to the official presets (#484).
- **PiG**: Upgrade to v0.9.0 (#482).

## [v0.21.0-rc.4] - 2026-12-03

This candidate covers changes since `v0.21.0-rc.3`.

### Changed

- **Colors**: The accent color is the sage green of the teapot avatar. The grays lose their pink cast, also in dark mode. The open Bot in the sidebar has the same mark as the open page. The send button is gray until you can send. Messages and the composer share one column.
- **Release downloads**: The release notes start with a table that tells which file to download. The app files now have the names that NSGo gives them: `dex-<version>-macos-arm64.dmg` and `dex-<version>-android-arm64.apk`. The Mac app comes as a disk image, not a ZIP. Update scripts that download them by name. The `dex_` and `dex-agent_` archive names do not change.
- **App updates**: Stable Mac and Android releases update themselves from the next stable release. On the Mac, use **Check for Updates…** or wait for the daily check. Release candidates update only to the next stable release. Install this release by hand once; later stable releases then arrive on their own.

## [v0.21.0-rc.3] - 2026-12-03

This candidate covers changes since `v0.21.0-rc.2`.

### Added

- **JavaScript plugins**: Install JS plugin packages from **Settings → Plugins**. The built-in Webhook and GitHub packages poll Sources and receive webhooks, give selected Bots tools such as `github_comment`, run `task.changed` Hooks, and can ask the Owner to approve a tool call (#414, #415, #417, #419, #422).
- **ACP CLIs on Machines**: A Local CLI provider can run its CLI on an Outbound Machine. **Settings → Providers** lists the ACP CLIs that each Machine finds on its login PATH (#459, #461, #462).
- **Files with `notify_user`**: A Bot can send a message and one file in one call, or only publish a file link. This replaces `deliver_file` (#450).
- **Vault for commands**: `bash`, `process_start`, and `monitor_set` accept `vault: true` to get every vault secret as an environment variable. Explicit `env` entries keep priority (#447).
- **Quiet hours**: `PUT /api/settings/quiet-hours` sets a global window that holds channel notifications until it ends. Replies, questions, and Web notifications are not held. It is off by default (#444).
- **Native apps**: On macOS, a Dex menu bar item, a Quick Ask panel (Control+Option+Command+Space), a merged title bar with sidebar vibrancy, and an app menu. On iOS and Android, a Bots-first shell with four native tabs and native Back. A status widget and a Live Activity show active runs and Board attention (#460, #463, #464, #466, #467).
- **MCP presets**: 100 presets in 7 categories, with search in English and Chinese (#473).

### Changed

- **ACP v2 only**: Local CLI providers must speak ACP v2. A CLI or adapter that speaks only v1 fails with "The CLI must support ACP v2". Update the command under the same provider ID. A Session made by a v1 adapter might not resume (#455, #465).
- **Vault storage**: Vault entries move from `<data dir>/vault/*.age` into `control.sqlite`, still age-encrypted. The first start imports the old files and leaves them in place. Delete the old `*.age` files after the upgrade, because they still decrypt with the live identity. A `control.sqlite` backup now includes the vault; keep `identity.txt` with it (#448).
- **Look and feel**: Warm teapot colors, the shadcn Luma style, and a mascot avatar for each Bot. While a run has no output yet, the chat shows the Bot avatar. One ⋯ menu in the chat title bar holds New session, Sessions, Automations, Artifacts, and Bot settings (#472, #474, #476, #477, #478).
- **Settings and Integrations**: Desktop shows a side navigation. Mobile opens a grouped Settings home (#468).
- **Live updates**: The Web UI gets change hints from `GET /api/events/stream` and polls less (#443).

### Fixed

- **Native connection screen**: Retry uses the edited address. **Back to workspace** stays after a failed switch. The offline status shows the probe error (#471).
- **Mac sign-out**: Clearing site data retries when WebKit writes late (#451).

### Removed

- **Go GitHub and Email plugins**: Remove the old adapters, their routes, tools, and **Settings → Integrations** page. The upgrade drops their settings and credentials, so back up `control.sqlite` first if you need them. It keeps their Task history, links, and held Events, and closes their open waits with a Timeline note. Install the JS GitHub plugin from **Settings → Plugins** and enter new credentials. It does not create Tasks from new issues. See [Removed Go plugins](docs/dev/plugins.md#removed-go-plugins) (#428).

## [v0.20.0] - 2026-11-27

This release covers all changes since `v0.19.1`, including `v0.20.0-rc.1` to `v0.20.0-rc.7`.

### Added

- **Task Board**: Add a Task ledger with `T-N` keys, Board and Task detail views, a Needs you attention queue, and live SSE updates. Tasks support subtasks, sibling dependencies, cross-Bot handoffs, links to several Bots and Sessions, and external runs through `dex task`, lease tokens, and `/api/tasks/*` (#208, #212, #222, #225, #226, #231, #337, #341, #347, #348, #349, #355, #357, #361).
- **Plugins**: Turn plugins on and off in Settings. Each plugin owns its database migrations. Built-in plugins: **GitHub** (pull requests, issues, reviews, and check suites through webhooks and scheduled pulls), **Webhook** (signed Task event sources), and **Email** (forwarded email and IMAP folder pulls) (#217, #220, #227, #232, #235, #237, #239, #240, #243).
- **Integrations**: Add an Integrations hub. Add a custom remote HTTP MCP server to a Bot, connect it with browser OAuth, and find Skills and MCP servers through presets and registry search. Google Workspace MCP presets request offline access (#321, #370, #375).
- **Secret vault**: Store shared and Bot secrets in an encrypted vault. Pass `vault:NAME` references to Bash, command Monitors, and MCP servers (#288).
- **Server operations**: In **Settings → About**, check for updates, select a release channel, upgrade or restart the server, back up `control.sqlite`, and view recent logs. An upgrade backs up the database before it replaces the binary (#267, #287).
- **Runner updates**: A runner with a writable binary downloads the matching version from Dex and restarts when it reconnects. Existing Linux runners at `/usr/local/bin/dex-agent` need a manual migration. See [Remote machines](docs/remote-machines.md#automatic-version-alignment) (#268).
- **Monitors and processes**: Replace session timers and `background_*` tools with bounded Monitors (`monitor_set`) and `process_*` tools for long-running commands (#259, #286, #335).
- **Channels**: Add Telegram managed bot setup, optional inbound webhooks for Telegram and Feishu, owner-scoped channel management tools, and input status reactions (#258, #317, #319, #320).
- **Automations**: Bind Automations to existing Sessions and alert through the Outbox when a run fails to start (#264, #265).
- **Runners**: Sessions can select any registered Runner. Runners have an optional description, which `runner_list` returns as `desc` (#249, #295).
- **Feedback**: Prepare public feedback drafts without a model call (#255).

### Changed

- **Canonical naming**: Align the database, API, CLI, and Web UI to **Bots** (`/api/bots*`, `/b/$botId`), **Sessions** (`/api/bots/{id}/sessions*`, `/b/$botId/s/$sessionId`), **Runners** (`local`, `runner`, `ssh`, `e2b`), **Automations**, **Secrets**, **Skills**, and **Integrations**. Settings has a new layout (#333, #338, #339, #340, #350, #352, #362, #364, #365).
- **Delivery**: Inbound receipts use `submissions`. Outbox owns delivery with one platform message per delivery. Session results, wakes, and Task wakes have separate receipts. Completed runs route to the last placed user input (#246, #314, #315, #316, #322, #324, #326, #327, #328, #329, #330, #359, #362).
- **Session admission**: Each Session has its own admission queue and retry backoff, so a stalled child does not hold Main or other Sessions. A Session is admitted while a cold default Runner opens (#310, #314).
- **Remote Machines**: Run up to 16 operations at the same time on one Runner connection. Keep Bot leases across short reconnects. Load the login shell `PATH` at `dex-agent` startup (#254, #276, #309, #310).
- **Runner installation**: New installs run as the account that runs the install command. On Linux, add `--dedicated` to use a separate account. Existing installations do not migrate (#272).
- **Control storage**: Store MCP server declarations and managed Skills on the control host. Use the `mcp_server_*` tools to manage MCP servers. Import legacy `AGENTS.md` files into Bot instructions on startup, and keep the source files with a `.migrated` suffix (#283, #284, #285).
- **Extension reloads**: Reload an idle Bot when supported settings or tools change. Manual file changes need a reload or restart (#289).
- **Tools**: Enable `tool_search` in owner sessions without MCP. Rename `read_dream_message` to `memory_source_read`. Rename `report_parent` to `session_report`, which takes only `content` and `final` (#290, #302).
- **Web Main**: Main offers Send while its children work. Main Stop cancels only the foreground task and keeps pending inputs, child Sessions, processes, and Monitors (#306).
- **Compaction**: Compact the session context locally without a model call (#293).
- **Bash**: The default `bash` tool timeout is 600 seconds instead of 120 seconds (#310).
- **Feishu**: Use the official Lark Go SDK (`v3.13.0`) for REST and WebSocket frames (#275).
- **PiG**: Upgrade to v0.8.0 (#373).

### Removed

- **Telegram**: Remove group chats (pending work is sealed on upgrade), the `telegram_message` tool, and agent speech output. Normal replies, previews, reactions, and audio transcription are unchanged (#323).
- **System turns**: Remove `stay_silent`. Top-level system turns finish without a message by default. Delegated child turns return their results.
- **Compatibility**: Remove follow-up commitment tracking, `/api/inbox/*`, retired child tool aliases, and pre-Board compatibility columns and paths (#331, #336, #353, #356).
- **Web**: Remove the Feedback button and `/feedback` slash command from the Web composer. Channel `/feedback` commands are unchanged (#274).

### Fixed

- **Database**: Apply `main` migrations that a `v0.19.1` release-branch database skipped (#242).
- **MCP**: Refuse a saved OAuth declaration that has no settings, and show the owner how to replace it (#372).
- **Runner**: Keep reading the legacy `environmentId` in `dex-agent` `device.json` (#368).
- **Tool schemas**: Encode an empty required list as `[]` (#271).

### Upgrade and rollback

- **Back up the data directory before you upgrade.** This release applies many schema migrations, including plugin migrations, the Task Board tables, and the renames of `agents` to `bots` and `conversations` to `sessions`. Bot directories (`<dataDir>/agents/<id>/`) stay in place.
- **Rollback needs the backup.** Automatic database downgrade is blocked after the plugin migrations apply. To roll back to `v0.19.x`, stop Dex and restore the pre-upgrade backup. This discards changes made after the backup.
- Dex ignores legacy `.env` and `mcp.json` files at the dex and Bot levels and does not import them. Move secrets into the vault and register MCP servers again. See [Skills and Integrations](docs/dev/skills-and-integrations.md).

## [v0.19.1] - 2026-11-21

### Fixed

- **Remote Machines**: Allow multiple bots to share a runner. Each bot starts in `workspaces/<bot-id>/workspace` under the runner state directory. Dex leaves files in the old `workspace/` directory in place (#230).
  - **Rollback to v0.19.0**: Back up `control.sqlite` before the upgrade. Replacing the binary alone does not restore the single-bot limit. Before starting v0.19.0, restore the pre-upgrade database backup or reduce each runner to at most one active bot and apply the database downgrade. Restoring the backup discards database changes since the backup. v0.19.0 uses `workspace/` again and does not move files from the new directories.

## [v0.19.0] - 2026-11-21

### Added

- **Remote Machines**: Connect runners to the controller over outbound WebSockets, with a pinned TLS listener (#198).
- **Execution Environments**: Dispatch work through environment backends and leases. Session tools, Routines, and session forks can run in a selected execution environment (#199, #202, #205, #206).

### Changed

- **Web**: Rename `Tasks` and `New task` to `Sessions` and `New session`. Existing URLs keep their routes (#207).
- **Docs**: Remove ADRs and make `docs/dev/architecture.md` the source of truth (#200).
- **Control**: Simplify the service environment and definitions (#195).

### Fixed

- **Sessions**: Wait for a queued steer before the child's tool is released (#204).
- **Tests**: Stabilize asynchronous App integration tests (#197).

## [v0.18.0] - 2026-11-19

### Added

- **Always-on Inbox & Batching**: Add a silent background command mode, in-turn waits, local-only child command wakes, and `FollowUpMode: durable.QueueAll` with atomic `InboxFollowUp` origin isolation (#186, #187).
- **Unified Outbox & Fail-Quiet System Turns**: Add `outbox_messages` and `outbox_files`, fail-quiet System Turn exit contracts (`notify_user`, `report_parent`, `stay_silent`, `system_error` fallback), `recent-outbox` prompt continuity, and folded silent System Turn traces in the Web UI (#188).
- **Bounded Follow-up Timers & Routine Outbox**: Add session-scoped `followup_timers` (`timer_set`, `timer_list`, `timer_cancel`, `delay >= 60s`, `horizon <= 7d`, `chain_depth <= 6`, max 32 active per session) and cut Routine alerts over to `outbox_messages` (#189).
- **Web UI Observability**: Add `GET/DELETE .../timers` and `GET .../outbox` APIs with a chat toolbar Timers & Outbox popover (#191).

### Fixed

- **Feishu**: Atomically revoke pending Feishu `outbox_messages` and `submissions` on credential deletion or `app_id`/`owner_id` change, and add isolated delivery/recovery boundary tests (#192).

### Changed

- **CI**: Shard `internal/app` race tests into 6 partitions and simplify mise tasks (#181, #182).

## [v0.17.0] - 2026-11-18

### Added

- **ExecEnv**: Decouple control plane from execution environment, adding `pi-env` and E2B sandbox lifecycle support (#168, #169, #171, #173).
- **Settings**: Add default bot configuration under `/settings` (#175).

### Changed

- **Web**: Move settings pages under `/settings` (#175).
- **Dev**: Run `dev:server` on port `18787` with `~/.dex-dev` (#176).

### Removed

- **Tests**: Replace legacy browser test scripts with `e2e` (#178).
- **Treewide**: Remove unused code, abstractions, and redundant tests (#177).

## [v0.16.1] - 2026-11-17

### Changed

- **Telegram**: Use Rich Messages for all new text delivery (#165).

### Removed

- **Telegram**: Remove legacy text and delivery shims (#166).

[Unreleased]: https://github.com/vaayne/dex/compare/v0.21.0-rc.9...HEAD
[v0.21.0-rc.9]: https://github.com/vaayne/dex/compare/v0.21.0-rc.8...v0.21.0-rc.9
[v0.21.0-rc.8]: https://github.com/vaayne/dex/compare/v0.21.0-rc.7...v0.21.0-rc.8
[v0.21.0-rc.7]: https://github.com/vaayne/dex/compare/v0.21.0-rc.6...v0.21.0-rc.7
[v0.21.0-rc.6]: https://github.com/vaayne/dex/compare/v0.21.0-rc.5...v0.21.0-rc.6
[v0.21.0-rc.5]: https://github.com/vaayne/dex/compare/v0.21.0-rc.4...v0.21.0-rc.5
[v0.21.0-rc.4]: https://github.com/vaayne/dex/compare/v0.21.0-rc.3...v0.21.0-rc.4
[v0.21.0-rc.3]: https://github.com/vaayne/dex/compare/v0.21.0-rc.2...v0.21.0-rc.3
[v0.20.0]: https://github.com/vaayne/dex/compare/v0.19.1...v0.20.0
[v0.19.1]: https://github.com/vaayne/dex/compare/v0.19.0...v0.19.1
[v0.19.0]: https://github.com/vaayne/dex/compare/v0.18.0...v0.19.0
[v0.18.0]: https://github.com/vaayne/dex/compare/v0.17.0...v0.18.0
[v0.17.0]: https://github.com/vaayne/dex/compare/v0.16.1...v0.17.0
[v0.16.1]: https://github.com/vaayne/dex/compare/v0.16.0...v0.16.1
