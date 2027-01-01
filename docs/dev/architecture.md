# Architecture

> Chinese visual guide: [架构图解（中文）](architecture.zh.md).

## The always-on cycle

A Dex Bot feels always on, but it spends most of its time asleep at zero token
cost. Durable inputs wake a Session for one bounded run, persist new state,
settle outputs, and return the Bot to sleep.

The target Bot and Session determine [instructions](bots.md#settings) and tool access.
The input receipt determines [delivery and authority](sessions.md#sessions) for each turn.

![The always-on cycle in Dex](../assets/always-on-cycle.png)

Source: [always-on-cycle.html](../assets/src/always-on-cycle.html).

Five core primitives close this loop:

| Primitive          | Dex implementation                                  | Role in the cycle                                                                           |
| ------------------ | --------------------------------------------------- | ------------------------------------------------------------------------------------------- |
| **Event Inbox**    | `control.sqlite` `submissions` + harness `pi.inbox` | Deduplicates and queues all inputs FIFO per Session.                                        |
| **Timers**         | Automations, Monitors, Dreams, Background Processes | Wakes Sessions without user input on schedules, script changes, or command exit.            |
| **Memory & Board** | Shared/per-Bot `memory/` Git repo + `tasks` Ledger  | Carries long-term notes, 24h Dream curation, and structured cross-Bot work state.           |
| **Permissions**    | Scoped Session tools, Task ACL, `ask_user` pauses   | Limits unattended runs and pauses for Owner confirmation via Board or Channels.             |
| **Outbox**         | `outbox_messages`, `outbox_files`                   | Starts quiet: Channel turns auto-reply; System turns stay silent unless `notify_user` runs. |

## Core boundaries

Dex runs HTTP, channels, business services, and bot execution in one Go
process (`cmd/dex`). Business services call `internal/engine` directly; the
engine uses the [local harness](../../harness/) for execution and model streams.
Dex owns the MCP connections.

![Dex core architecture and three hard boundaries](../assets/architecture.png)

Source: [architecture.html](../assets/src/architecture.html).

Three hard boundaries keep the single process modular and recoverable:

1. **Business and execution data**: Business services and the engine own
   separate tables in one `control.sqlite` file. Control calls Engine
   through typed Go methods with a stable `request_id`.
2. **Decoupled Delivery**: `live.Hub` streams typed transcript events directly
   from Engine to Web over SSE. Channel replies go through a durable per-peer
   Outbox so slow clients or platform retries never block model runs.
3. **Control Host vs Session Runner**: Memory, Vault decryption, and MCP stay
   on the control host. Shell commands and file tools run on each Session's
   selected Runner (Local, SSH Machine, or Outbound `dex-agent`)
   without silent fallback.

## Data ownership

`control.sqlite` holds settings, Bots, Sessions, input receipts, channel
pairings, Events, Tasks, and Questions. `plugins` stores Plugin settings.
`event_subscriptions` stores subscriptions, `event_batches` stores frozen triage batches,
and `bot_plugin_tools` stores per-Tool Bot grants. `shared_plugin_tools`
stores grants for all Bots. `blocked_plugin_tools` stores per-Bot exceptions.
Dex compiles Plugin source files into memory. Plugins cannot add tables.

`internal/event` owns Events and receipts. Event intake commits the Events
with the poll cursor and matches trusted Monitors. Triage batches enter the
Session Inbox through the business submission transaction. Main receives
selected Event references after successful settlement. `internal/task`
owns the Task projection, object links, and append-only Timeline. Legacy
Events and Board holds remain available after the
[Plugin upgrade](plugins.md#upgrade-from-v1-plugins). The Channel
Webhook Queue is a separate intake buffer.

`<data dir>/artifacts/` holds the Artifacts of all Bots. Each
`<data dir>/agents/<id>/` holds a workspace and `.agents/`.
One process holds the data directory lock. Goose creates the execution tables
in `control.sqlite`. One `Bots` engine opens one shared native Harness and one
execution store on `control.sqlite` (`ensureShared`), with one task scheduler
for all Bots. Execution IDs are globally unique and allocated in SQLite.
`upgrade.Storage` selects one of three paths. Every path runs `db.Open` to
apply pending Goose migrations. This includes
`20270101000000_shared_execution_owner.sql` (durable schema v5), which checks
that every non-null `sessions.execution_id` resolves to a conversation of the
same Bot (also when native tables are otherwise empty), that all five
`exec_record_ids` record types match their typed tables with one owner, that
`parent.at` is visible in the parent lineage, and that `owner.taskId` belongs
to `owner.conversationId`, plus document scopes, compact receipt keys, and
foreign keys. Any failed check rolls back the migration transaction and leaves
v4 IDs, `bot_id`, and old receipt keys unchanged. The migration then backfills
`conversation_owners` from the old `bot_id`, rewrites `dex.compact.receipt`
keys with the Bot namespace, and drops `exec_record_ids.bot_id`.

- Unified database with the channel-targets migration applied (`state.unified`
  and `state.channels`, Goose `20261230162636`): `Storage` creates no backup
  or candidate and does not rename `control.sqlite`. Normal startup `db.Open`
  migrates `control.sqlite` directly in place. Execution IDs stay unchanged.
- Unified database without the channel-targets migration (`state.unified` and
  not `state.channels`): `Storage` still uses snapshots, a candidate, and
  atomic replacement, but `prepareUpgrade` skips split import and merge. It
  runs `db.Open` on the candidate to apply pending Goose migrations.
  Execution IDs stay unchanged and are never shifted a second time.
- Split per-Bot databases: Dex makes SQLite snapshots with `VACUUM INTO`
  (including committed WAL data) of `control.sqlite` and each
  `agents/<bot>/state.sqlite` in a new `execution-backup-*` directory under
  the data directory. It migrates the candidate through `20261231100000`
  (durable schema v4) before merging and opens split sources at durable
  schema v4. It imports each Bot's records into a separate range of execution
  IDs and commit sequences and preserves business Session IDs.

For the two paths that replace `control.sqlite`, Dex checks session execution,
SQLite integrity, and foreign keys on the candidate before replacement. A
`.execution-upgrade` symlink lets startup finish an interrupted switch. Dex
renames the candidate atomically and moves old `state.sqlite` files to
`original` inside the backup directory, outside the Bot homes. If validation
fails, startup stops. Correct the reported problem and restart. Keep enough
free space for snapshots, working copies, and merged database. Do not delete
source files or the pending link. This section describes forward upgrade only.
Downgrade to a previous release is not specified here.

A single database that still has Bot-owned channel settings uses the same
snapshot and replacement process. Dex keeps its execution IDs and sequences.
See [Channel upgrades](channels.md#shared-channels) for the account mapping.

A Session has a stable business ID. Its nullable, globally unique
`sessions.execution_id` identifies one native conversation. The
`conversation_owners` table in `control.sqlite` maps `conversation_id` to
`bot_id`. A direct `conversation_owners` row is required (`resolveOwner`
rejects a missing row); `parent` and `owner` links are only checked to match
that direct owner, never to supply it. Each `Ref` lookup checks `Ref.BotID`
against this owner and returns `ErrNotFound` on mismatch. `exec_record_ids` has no `bot_id`
column. Each conversation gets its model set, tool registry, and permissions
from its owning Bot (see [Execution](execution.md#native-execution-boundary)).
Compaction receipts use Bot-prefixed keys in session document scope. SQLite
reserves IDs in write transactions. Gaps are valid. Each write transaction
locks the writer before it reads the next commit sequence. `CloseBot` closes
only the target Bot's runtime resources after checking its active work, and
keeps the shared store and Harness open. Deleting a Bot runs `DeleteBotData` in
the business transaction. It deletes only execution records for that Bot's
conversation IDs (from `conversation_owners` and `sessions.execution_id`) and
its owner-prefixed compaction receipts, then deletes its `conversation_owners`
rows. After commit, `ForgetConversations` releases cached conversation
dependencies and owner state for those IDs, and `DeleteLease.CommitClose` evicts
and closes idle (`!h.active`) DexOAR handles of that Bot (`evictBot`) before
closing its runtime extras.

Business `tasks` and `submissions` track Board work and input receipts.
Engine `exec_tasks`, `exec_submissions` and `exec_documents` track native work,
admission and the queued inputs in `pi.inbox`. A database backup contains
both sets of tables. Back up workspace files and keys separately.

## Message flow

Triggers that schedule a Session turn use `submissions`. Settlement follows
the input origin and explicit tools. An Event subscription can store Events without queuing
a turn.

![Trigger to Inbox to Execution to Outbox pipeline](../assets/trigger-inbox-outbox.png)

Source: [trigger-inbox-outbox.html](../assets/src/trigger-inbox-outbox.html).

Admission and settlement use separate transactions. Each
submission uses a stable `request_id` for idempotent admission and settlement:

![Admission, execution, and settlement](../assets/message-flow.png)

Source: [message-flow.puml](../assets/src/message-flow.puml).

1. The client sends a message with a request ID. The session service saves
   its intent and origin. It rejects ordinary input without a selected model.
2. The session service creates and links an execution conversation on first
   use. It calls `Bots.Submit` with the stable request ID. The harness commits admission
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

Creation and binding use separate transactions. An interrupted creation or fork can
leave an unreferenced native conversation. A restart reacquires admitted work
by request ID. It does not guarantee that external actions occur once.

## Multi-Bot and Board

The [Board](tasks.md#board) shows Tasks across Bots. Each Task has one
Assignee Bot. Project Main manages the Task when it belongs to a Project.
Otherwise, the Assignee Bot's Main manages it. A Task Session executes the
work and can delegate to child Sessions across Bots. The Task Session submits
evidence for review. Main or the Owner can accept the work
or send feedback through the Timeline. Feedback resumes the same Session
and keeps the current Task generation.

![Multi-Bot delegation and Board collaboration](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

See [Tasks](tasks.md) for Task access control and Event routing, and
[Sessions](sessions.md#internal-delegation) for child delegation.

The [proposed Project architecture](../design/project-architecture.md)
keeps the default Bot for direct chat. A separate built-in Coordinator
runs one Main per Project. The [storage proposal](../design/project-schema.md)
keeps each Bot's home and makes the Project reference optional on work.

## Agent loop and extensions

Around the core harness loop sit Dex's extension and file pipelines:
three-tier Skills (Global, Bot Git, and working directory), outbound MCP servers,
Event and Tool Plugins, Vault and 1Password secrets, inbound uploads and
optional STT transcription, and Artifacts from `notify_user`.

![Agent loop and extensions](../assets/extensions-and-files.png)

Source: [extensions-and-files.html](../assets/src/extensions-and-files.html).

See [Skills and Integrations](skills-and-integrations.md), [Plugins](plugins.md),
and [Files](files.md) for detailed contracts and reload rules.

## Runtime modules

`cmd/dex` and `apps/native/internal/inapp` supply the embedded `apps/web`
handler and the embedded built-in plugins from `plugins/` to
`internal/app`. The app connects services without importing plugin
implementations. `internal/pluginhost` validates packages and runs Event
collectors and Tools in separate QuickJS invocations. Native and CLI code
mode share four outer slots. Tools, webhooks, and polls share four leaf slots.
The leaf VM has a scoped host interface. One package can provide either module
independently. See [Plugins](plugins.md).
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
`http.Handler`. The desktop OAR MCP bridge uses a loopback TCP listener.
Local MCP OAuth opens a separate loopback relay on demand. See the
[Native Client](native-client.md) for the relay boundary and the Web contract.

## Service and updates

`cmd/dex` manages per-user services and Dex updates. See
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
starts. Dynamic model discovery runs in the background. Dex reads models
from OAR on the provider Runner through the embedded `dex-oar` daemon. The
Session Runner owns the workdir. A Session override takes precedence over the
Project location. Without either selection, Dex uses the local Bot workspace. The model and its optional thinking level are
independent of this location. If the provider uses a different Runner, the CLI
starts in a separate directory and uses the Dex MCP bridge to access the
workdir through `runner_*` tools. For default OAR providers (`dex-oar`, `oar`,
or empty command), Dex and `dex-agent` supervise an embedded stdio JSON-RPC 2.0
daemon built on `@botiverse/oar` (requiring Node.js 24+), reuse warm session
handles across turns, and add replies to the native transcript. On a Machine,
Dex checks the host key, working directory, and `dex-oar` capability (or
`spawn-once` for custom executable paths). Dex records the native ID from the
first OAR event. The next turn waits for cleanup. See
[OAR CLI providers](sessions.md#oar-cli-providers).
`GET /api/health` exposes
readiness as `runtimeReady`. Health and Settings remain available during
discovery. A cold Bot cannot open during discovery, so its receipts can stay
pending. History, reload, and model checks that need discovery return `503`.
SSE clients reconnect. Cold open loads Bot extensions and MCP into Bot
resources before publishing its dependencies to the shared Harness. Each
Session opens its Runner lease after that barrier.

Shutdown cancels and joins discovery. The cleanup path also handles startup
failure. It stops scheduler jobs and Channels before the session consumer,
then closes execution resources and business storage. Startup holds shared
scheduling (`HoldScheduling`). `RecoverSessions` registers interrupted child
work and input withdrawals before `StartScheduling` applies withdrawals and
isolation and calls `Resume` on the one shared Harness. Reload or an ended
native watch closes its SSE stream. The browser reconnects for a new snapshot.

## Web cache updates

Shell opens `GET /api/events/stream` for Bot, Session, Board, Automation, and
Artifact queries. Services publish topic hints after control database commits
or after file and channel runtime changes. The in-memory broker combines hints
for each client and does not wait for a client to read them.

The stream has no event IDs or replay. On each `ready` event, Web refreshes all
covered queries to recover changes made while disconnected. Native transcript
streams stay separate.
Artifact changes appear on the next query fetch.

## Security

The Local Runner, control-host stdio MCP servers, and local OAR runtimes
run as the Dex user. They can read files that user can read. On a Machine,
`dex-agent` exposes the `dex-oar` RPC bridge for embedded OAR (and keeps
`spawn-once` for custom executable paths), running with the Machine account's
permissions and login. Dex does not pass its own environment or user MCP
servers to that CLI. A CLI on Local or on a Machine can call the
[Dex MCP tools](sessions.md#oar-cli-providers) selected for its turn.
The stdio bridge runs on the CLI host. Both HTTP routes check the same active
turn grants. Neither an Owner cookie nor a Machine token authorizes a call.
Dex checks MCP calls against native tool policies and Owner approvals. The
CLI tools run with Full access outside this gate.
See [Runner selection](sessions.md#session-runners) and
[tool environment and vault](skills-and-integrations.md#tool-environment-and-mcp).

The HTTP API checks access tokens on non-loopback listeners and uses
`http.CrossOriginProtection` for cross-site writes. Before exposing the
loopback listener through a proxy, follow the [HTTPS setup](../../README.md#deploy-an-https-entry-point).
Paired private input has Owner authority. Revoking a pairing ends its reply
route without revoking input that Dex already accepted.

Dex creates its data directory with mode `0700`. Restrict access to the
complete directory and its backups. `control.sqlite` can contain plaintext
provider and channel credentials and message bodies. Event subscription and Tool
credentials, managed Telegram credentials, vault entries, and MCP OAuth
grants are age ciphertext in the `vault_entries` table. The key is
`<data dir>/vault/identity.txt`, so a database backup alone grants nothing, and
a restore needs the original identity. Treat shared memory as input data. A poisoned memory entry can reach
later Sessions; Git history records the edits.

## Upgrade to Projects

1. Stop Dex and all other writers. Keep the previous binary. Make a protected
   copy of the complete data directory, including the vault identity, Bot
   homes and SQLite sidecar files. Verify the copy before you start Dex.
   Back up external working directories separately.
2. Start the new binary with the same data directory. Dex migrates
   `control.sqlite` on open. Existing Sessions, Tasks and Automations keep
   their IDs and have no Project. A directory cannot identify a Project.
   Sessions and independent Automations without a saved Runner keep the
   applicable Bot location before Dex drops the Bot location columns.
   Schedules that target a Session use that Session's location.
3. Check a historical conversation, a Task key and an Automation run against
   the backup. Check the Runner and directory before you resume work.
   On a new installation, Dex is available for direct chat. The first
   Project creates Coordinator and a separate Project Main. A Project does
   not grant access to another Bot's files or tools.

For recovery, stop Dex. Keep the upgraded directory separate for diagnosis.
Restore the complete copy to the original path with its original permissions.
Start the previous binary and repeat the history checks. A restore excludes
writes after the backup. Do not run the old binary on the upgraded database.

## Subsystems

- [Bots](bots.md): settings, memory, and permanent deletion.
- [Sessions](sessions.md): Main, child sessions, and Runners.
- [Tasks](tasks.md): Board and Task access.
- [Plugins](plugins.md): installable packages with Events and Tools.
- [Execution](execution.md): engine, transcript, Monitors, and Processes.
- [Files](files.md): Artifacts, uploads, and channel file delivery.
- [Channels](channels.md): pairing, intake, and Outbox.
- [Skills and Integrations](skills-and-integrations.md): skills, MCP, vault, and reload.
- [Automations](automations.md): schedules, runs, and results.
- [Web client](web.md): routes, client state, embedded panes, and previews.
- [Native Client](native-client.md): workspace hosting, Web contract, and OS services.
- [Remote Desktop](remote-desktop.md): TailRemote discovery and Viewer lifecycle.
