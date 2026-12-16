# Architecture

> Chinese visual guide: [架构图解（中文）](architecture.zh.md).

## The always-on cycle

A Dex Bot feels always on, but it spends most of its time asleep at zero token
cost. Durable inputs wake a Session for one bounded run, persist new state,
settle outputs, and return the Bot to sleep.

![The always-on cycle in Dex](../assets/always-on-cycle.png)

Source: [always-on-cycle.html](../assets/src/always-on-cycle.html).

Five core primitives close this loop:

| Primitive          | Dex implementation                                  | Role in the cycle                                                                           |
| ------------------ | --------------------------------------------------- | ------------------------------------------------------------------------------------------- |
| **Event Inbox**    | `control.sqlite` `submissions` + PiG `pi.inbox`     | Deduplicates and queues all inputs FIFO per Session.                                        |
| **Timers**         | Automations, Monitors, Dreams, Background Processes | Wakes Sessions without user input on schedules, script changes, or command exit.            |
| **Memory & Board** | Shared/per-Bot `memory/` Git repo + `tasks` Ledger  | Carries long-term notes, 24h Dream curation, and structured cross-Bot work state.           |
| **Permissions**    | Scoped Session tools, Task ACL, `ask_user` pauses   | Limits unattended runs and pauses for Owner confirmation via Board or Channels.             |
| **Outbox**         | `outbox_messages`, `outbox_files`                   | Starts quiet: Channel turns auto-reply; System turns stay silent unless `notify_user` runs. |

## Core boundaries

Dex runs HTTP, channels, business services, and bot execution in one Go
process (`cmd/dex`). Business services call `internal/engine` directly; the
engine uses [PiG](https://github.com/MichaelKinsy/PiG) for execution, models,
and MCP.

![Dex core architecture and three hard boundaries](../assets/architecture.png)

Source: [architecture.html](../assets/src/architecture.html).

Three hard boundaries keep the single process modular and recoverable:

1. **Control Plane vs Execution Plane (Dual-DB)**: Business services own
   `control.sqlite` and never open a Bot's `state.sqlite`. Control calls Engine
   through typed Go methods with a stable `request_id`.
2. **Decoupled Delivery**: `live.Hub` streams typed transcript events directly
   from Engine to Web over SSE. Channel replies go through a durable per-peer
   Outbox so slow clients or platform retries never block model runs.
3. **Control Host vs Session Runner**: Memory, Vault decryption, and MCP stay
   on the control host. Shell commands and file tools run on each Session's
   selected Runner (Local, SSH Machine, Outbound `dex-agent`, or E2B Sandbox)
   without silent fallback.

## Data ownership

`control.sqlite` holds settings, Bots, Sessions, input receipts, channel
pairings, Events, Tasks, and Questions. Core `plugins`, `plugin_sources`, and
`bot_plugins` tables hold installed JS packages, their settings, and the
plugins that each Bot selected for Tools. Each `plugins` row also keeps the
Hook cursor, a `task_entries.id`. A `tool` Question keeps its one-call
approval in `questions.approval`. Plugins cannot add tables. See
[Removed Go plugins](plugins.md#removed-go-plugins) for the old adapter data.

`internal/event` owns `events`, `event_receipts`, and `event_holds`. It calls
the Task Ledger in the intake transaction. `internal/task` owns Task state,
including links, waits, and the append-only `task_entries` Timeline. The
Channel Webhook Queue is an internal intake buffer.

`<data dir>/artifacts/` holds the Artifacts of all Bots. Each
`<data dir>/agents/<id>/` holds a workspace, `.agents/`, and
`state.sqlite`. Only the engine opens the execution store. It owns native
admission, queued inputs, runs, transcripts, and tool calls. The Session
Inbox spans both databases: `submissions` tracks business intent and
receipts, and PiG `pi.inbox` documents track queued inputs after native
admission. Business services use typed engine calls. A file lock prevents
two runtimes from opening the same data directory.

## Message flow

All six trigger sources converge into `submissions` and fan out at settlement
according to input origin and explicit tools:

![Trigger to Inbox to Execution to Outbox pipeline](../assets/trigger-inbox-outbox.png)

Source: [trigger-inbox-outbox.html](../assets/src/trigger-inbox-outbox.html).

Because `control.sqlite` and `state.sqlite` do not share a transaction, every
submission uses a stable `request_id` for idempotent admission and settlement:

![Dual-DB admission, execution, and settlement](../assets/message-flow.png)

Source: [message-flow.puml](../assets/src/message-flow.puml).

1. The client sends a message with a request ID. The session service saves
   its intent and origin. It rejects ordinary input without a selected model.
2. The session service creates and links an execution conversation on first
   use. It calls `Bots.Submit` with the stable request ID. PiG commits admission
   before returning a handle. Only then does control write `admitted_at`.
3. If either write fails, reconciliation submits the same ID. A pending
   business receipt alone does not prove native admission. Sessions have
   independent delivery gates and retry delays. Receipt insertion order sets
   the order within a Session. See [slow input diagnosis](sessions.md#diagnose-a-slow-session-input).
4. The engine runs the model and tools. `live.Hub` streams the engine's typed
   events. Queued input comes from the native Inbox.
5. The session service stores the native outcome. The same transaction adds
   any eligible channel reply to the Outbox. See [reply routing](sessions.md#input-and-replies)
   and [shared delivery](channels.md#shared-channels).

The two stores do not share a transaction. An interrupted creation or fork can
leave an unreferenced native conversation. A restart reacquires admitted work
by request ID. It does not guarantee that external actions occur once.

## Multi-Bot and Board

The [Board](tasks.md#board) shows Tasks across Bots. Each Task has one
Assignee Bot. Its Main Session manages the Task. A dedicated Task Session
executes the work and can delegate to child Sessions across Bots. The Task
Session submits evidence for review. Main or the Owner can accept the work
or send feedback through the Timeline. Feedback resumes the same Session
and keeps the current Task generation.

![Multi-Bot delegation and Board collaboration](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

See [Tasks](tasks.md) for Task access control and Event routing, and
[Sessions](sessions.md#internal-delegation) for child delegation.

## Agent loop and extensions

Around the core PiG Agent Loop sit Dex's extension and file pipelines:
three-tier Skills (Global, Bot Git, and Project `cwd`), outbound MCP servers,
inbound Event Source plugins, Vault and 1Password secrets, inbound uploads and
optional STT transcription, and Artifacts from `notify_user`.

![Agent loop and extensions](../assets/extensions-and-files.png)

Source: [extensions-and-files.html](../assets/src/extensions-and-files.html).

See [Skills and Integrations](skills-and-integrations.md), [Plugins](plugins.md),
and [Files](files.md) for detailed contracts and reload rules.

## Runtime modules

`cmd/dex` and `apps/native/internal/inapp` supply the embedded `apps/web`
handler and the embedded JS packages from `plugins/builtin` to
`internal/app`. The app connects services without importing plugin
implementations. `internal/pluginhost` starts a fresh PiG compiler VM for
each JS webhook, poll, Tool, or Hook call and shares four process-wide slots
with model code mode. Webhooks and polls write Events. A Tool is a model tool
of a Bot that selected the plugin. A `task.changed` Hook reads committed Task
entries after the commit and writes nothing to Dex. A `toolBefore` Hook is a
tool policy. The engine `tool-gate` extension runs the policies before each
tool call, and an `ask` becomes an Owner Question in the Session.
The server mounts the supplied Web handler at `/`.

The root `go.mod` serves both hosts. Core packages under `internal/` do not
import `apps/`. `cmd/dex` does not import `apps/native/`, NSGo, the PiG TUI,
or the PiG extension host. `cmd/dex-agent` does not depend on `apps/`,
`internal/app`, `internal/settings`, `internal/session`, or `internal/engine`.
Production entry points do not link test helpers. The `mise run check native` command
checks these boundaries.

Bot and Session do not depend on channel packages. The app binds channel
policy before it starts recovery. Platform adapters own channel rules and
Session owns the effect writer. Session invokes the bound checks in that
transaction. See [channel intake and delivery](channels.md#shared-channels).

The native app starts and stops the local runtime when the Owner opens or
leaves a local workspace. It sends local Web requests directly to an
`http.Handler`. The desktop ACP MCP bridge uses a loopback TCP listener.
Local MCP OAuth opens a separate loopback relay on demand. See the
[Native Client](native-client.md) for the relay boundary and the Web contract.

## Service and updates

`cmd/dex` manages per-user services and CLI updates. See
[service commands and recovery](../../README.md#run-and-manage-dex).
`internal/server` serves `/api/system/*` through `internal/host/sysops` for release
settings, upgrade progress, restart, hot backups of `control.sqlite` in
`<data dir>/backups/` (they include encrypted vault values, and reading them
needs `vault/identity.txt`), and recent logs from an in-memory buffer. Upgrade verifies the replacement binary before
an in-place restart via `syscall.Exec`.

`session.Service` owns the two-minute maintenance lease. The engine closes
admission and checks active operations, durable work, settlement, and memory
commits. If busy, it reopens admission. A global gate orders receipt commits,
withdrawal, and Monitor cancellation with lease confirmation. After confirmation,
Web input gets `409` before receipt creation. Earlier commits can return `202`
and remain pending. Channel input can also retain a pending receipt. Clients
retry with the same request ID. Lease release or expiry resumes admission.
A restart clears the in-memory lease. The gate also blocks new transcript
acquisitions that can open a Harness, without closing existing subscriptions.

## Startup and shutdown

Startup registers saved provider credentials and static models before HTTP
starts. Dynamic model discovery runs in the background. ACP discovery accepts
ACP v2 with session support or ACP v1 with session resume or load support. It
reads models from the Runner of each ACP provider. The Session Runner owns the
workdir. If the provider uses a different Runner, the CLI starts in a
separate directory and uses the Dex MCP bridge to access the workdir through
`runner_*` tools. Dex starts a new CLI process for each turn and adds its reply to the native transcript.
On a Machine, Dex checks the host key, project path, and `spawn-args` capability
before it uses `spawn`. The same outbound connection carries ACP stdin and stdout. Dex saves the
process group before it sends the first ACP request. Dex saves the native input
ID just before it sends the prompt. The next ACP turn waits for process cleanup
before it reads that record. ACP turns can also receive wakes and child results.
In Claude sessions, Dex sets the tool deny list based on which MCP servers Dex
supplies for that turn.
[OAR CLI providers](../oar.md) use the same Runner and Session checks.
Dex passes the prompt at launch and saves the session ID from the first OAR event.
See [local ACP CLI providers](sessions.md#local-acp-cli-providers).
`GET /api/health` exposes
readiness as `runtimeReady`. Health and Settings remain available during
discovery. A cold Bot cannot open during discovery, so its receipts can stay
pending. History, reload, and model checks that need discovery return `503`.
SSE clients reconnect. Cold open loads shared extensions and MCP before
publishing a Harness. Each Session opens its Runner lease after that barrier.

Shutdown cancels and joins discovery. The cleanup path also handles startup
failure. It stops scheduler jobs and Channels before the session consumer,
then closes execution resources and business storage. Recovery registers
interrupted child work before Harness resume. Reload or an ended native watch
closes its SSE stream. The browser reconnects for a new snapshot.

## Web cache updates

Shell opens `GET /api/events/stream` for Bot, Session, Board, Automation, and
Artifact queries. Services publish topic hints after control database commits
or after file and channel runtime changes. The in-memory broker combines hints
for each client and does not wait for a client to read them. ACP mode lists,
command lists, and the negotiated Steer capability stay in the model catalog.
When they change, Dex publishes a Settings topic without a database write.

The stream has no event IDs or replay. On each `ready` event, Web refreshes all
covered queries to recover changes made while disconnected. Native transcript
streams stay separate.
Artifact changes appear on the next query fetch.

## Security

The Local Runner, control-host stdio MCP servers, and local ACP commands
run as the Dex user. They can read files that user can read. On a Machine,
`dex-agent` uses `spawn` to start the ACP CLI with the Machine account's
permissions and login. Dex does not pass its own environment or user MCP
servers to that CLI. A CLI on Local or on a Machine can call the
[Dex MCP tools](sessions.md#local-acp-cli-providers) selected for its turn.
The stdio bridge runs on the CLI host. Both HTTP routes check the same active
turn grants. Neither an Owner cookie nor a Machine token authorizes a call.
Dex checks MCP calls against native tool policies and Owner approvals. The
CLI's own tools run outside this gate. On a Main or top-level Web user turn,
Dex can ask the Owner to approve a CLI permission request. If the provider has
auto-approval enabled, Dex selects `allow_once` when available. Otherwise a
turn that cannot ask the Owner denies the request. Discovery always denies
permission requests.
See [Runner selection](sessions.md#session-runners) and
[tool environment and vault](skills-and-integrations.md#tool-environment-and-mcp).

The HTTP API checks access tokens on non-loopback listeners and uses
`http.CrossOriginProtection` for cross-site writes. Before exposing the
loopback listener through a proxy, follow the [HTTPS setup](../../README.md#deploy-an-https-entry-point).
Paired private input has Owner authority. Revoking a pairing ends its reply
route without revoking input that Dex already accepted.

Dex creates its data directory with mode `0700`. Restrict access to the
complete directory and its backups. `control.sqlite` can contain plaintext
provider and channel credentials, legacy Source secrets, and message bodies.
JS Source secrets, managed Telegram credentials, vault entries, and MCP OAuth
grants are age ciphertext in the `vault_entries` table. The key is
`<data dir>/vault/identity.txt`, so a database backup alone grants nothing, and
a restore needs the original identity. Treat shared memory as input data. A poisoned memory entry can reach
later Sessions; Git history records the edits.

## Subsystems

- [Bots](bots.md): settings, memory, and permanent deletion.
- [Sessions](sessions.md): Main, child sessions, and Runners.
- [Tasks](tasks.md): Board and Task access.
- [Plugins](plugins.md): optional Event sources and plugin Tools.
- [Execution](execution.md): engine, transcript, Monitors, and Processes.
- [Files](files.md): Artifacts, uploads, and channel file delivery.
- [Channels](channels.md): pairing, intake, and Outbox.
- [Skills and Integrations](skills-and-integrations.md): skills, MCP, vault, and reload.
- [Automations](automations.md): schedules, runs, and results.
- [Web client](web.md): routes, client state, embedded panes, and previews.
- [Native Client](native-client.md): workspace hosting, Web contract, and OS services.
