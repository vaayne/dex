# Sessions

This document describes Main, separate Web sessions, and internal delegation
through child sessions.

## Sessions

Main is the Bot's default communication endpoint. Its front-desk instructions
and channel controls do not confer user authority. All Sessions admit a durable
submission through the same queue. The producer, kind and parent reference
identify the source. A wake can inherit a Web or channel route without becoming
a user request. A tool must still check the route and the live receipt where required.

Automation and Monitor scans dispatch independent due items in order and stop
starting work on cancellation. They retain separate deadlines and replay rules.
After commit, scheduled inputs and Process results signal the same Session queue.
Stop and recovery share the delivery gate. A busy gate never blocks another Session.

Control stores the parent of a child session in `sessions.parent_id` and the
turn that created work for it in `submissions.parent_request_id`. A child session is a
Session that a parent session created. It keeps bash and all coding tools, and the user
can write to it at any time. The engine owns its transcript and execution records.
Business services do not query execution SQLite. There is no user goal lifecycle
or automatic retry chain.

Each bot has one Main session with channel key `main`. The unique
bot/key constraint makes `GET /api/bots/{botId}/sessions/main` safe to repeat.
It creates the control record on demand. Messages use
`POST /api/bots/{botId}/sessions/{sessionId}/messages`. Main defaults to the Bot's model and
thinking settings.
`POST /api/bots/{botId}/sessions` takes no body and returns a
session (`201`).
Its stored channel key starts with `chat:`. One SQLite write reuses the newest Web session
with no ordinary message, or creates one. Concurrent opens reuse the same row.
The first message and its title commit together. The title has at most
60 characters. Longer text uses its first 59 characters and an ellipsis. A file-only
message uses the first file's name. Each Session has its own execution conversation.
It defaults to the bot's model settings and uses its instructions and shared memory.
It does not read
main's model context or send its answers to main.

`GET /api/bots/{botId}/sessions` lists session summaries
by `updatedAt` descending, then ID descending. `updatedAt` is the latest
session creation, or input creation or settlement. List and detail use the
same rule. The list excludes Main, dreams, and Sessions with no message. A child
session is a row with `parentId`. Navigation uses the `activity` summary from the Session list and Main.
The `sessions` field in `GET /api/board/attention` uses the same state
projection, but lists only active work and unread results. `busy` alone does not mean an input is running.

### Composer settings

Main and all other non-dream sessions use the same composer controls. Settings opens
a non-modal popover next to the gear. It shows Runner, Project, and the ACP
controls that the current model supports. Browse or save a directory in the
same panel. A project change takes effect with the next message.

`runnerEditable` reports whether a session can still pick its Runner.
The server uses the same conditions as the Runner write: no native execution,
no fork origin, and no input receipt. Locked sessions still show the effective
Runner. A change in progress blocks composer sends. If an input locks the Runner
before a save, the composer refreshes the session and uses the saved Runner.

<a id="sidebar-state"></a>

### Activity entry

The session service computes the state in this order:

| State            | Rule                                                                                                             |
| ---------------- | ---------------------------------------------------------------------------------------------------------------- |
| `attention`      | An open Question or an ACP interaction waits for the Owner.                                                      |
| `running`        | Pending input was admitted (`since` is the oldest admission), or an active Monitor is registered on the Session. |
| `queued`         | Pending input waits. `offline` means it waits for a disconnected Runner.                                         |
| `done`, `failed` | The latest ended input of a top-level Web Session ended after `seen_at`.                                         |

The Session list can also show `idle`, which does not add to Board attention. `done` is a `done` receipt. `failed` is a failed or interrupted receipt.
A stop, a withdrawal, or a rejection while busy does not make an unread result.
Child Sessions report to their parent.

Live Sessions aggregate Session state across all Bots from `GET /api/board/attention` into three collapsible groups:

- **Needs you** (shown only when `> 0`, auto-expanded): every Session in `attention`, unread `failed`, `stalled`, or `offline`, including Main and penetrated child Sessions (with `parentTitle` when available).
- **Running** (shown only when `> 0`, expanded by default with count): non-Main Sessions in `running` or `queued`, plus any Session (including Main) with `activeMonitors > 0`. Each Task delivery Session appears once.
- **Recent** (always present, expanded by default): unread `done` top-level Sessions (with a green dot and one-click mark-read) followed by up to five local visits on this device (newest visit first, excluding the current Session and rows already in Needs you / Running / unread), plus the **All sessions** footer link.

Across Web and Native on Desktop, Pad, and Mobile, the header always shows one compact status pill (`Needs you` → `Running` → `Unread` → `Idle`) at the far right. It opens the Live Sessions list in a `360px` popover on Desktop and Pad, or a bottom sheet on Mobile. Neither the sidebar nor the mobile drawer embeds a Sessions section.

Recently opened keeps up to twenty visits on this device, newest visit first.
Only opening a loaded non-Main Session records a visit. A title change
updates the stored title without moving the visit. Remove and Clear change only
local visits. They do not change history or unread state. Browser storage is
per origin. The native app stores visits by workspace target. Neither syncs
across devices.

Only a busy running Session can look stalled. The server gives the deadline: an
active tool reaches 30 minutes, or no tool is active and the last activity
reaches 5 minutes. Clients poll while any Session has `busy: true` and update
the display on a clock. This hint does not change execution or which actions
the Owner can take.

`POST /api/bots/{botId}/sessions/{sessionId}/seen` sets `sessions.seen_at`.
It changes the row only when a result is unread. The Web session page calls
it while the page is visible and the Board reports an unread result for that
session. Any unread row can be marked as read without opening it, and **Mark read**
in **Recent** marks all unread `done` results. Neither changes `updatedAt`.
Admission, ACP interactions, seen changes, and Runner connections
refresh both navigation and Board data.

**All sessions** opens `/sessions`. The list searches by title or Bot name
and filters by Bot or kind. It merges the existing Bot lists by executing Bot
and Session ID. `/b/{botId}/sessions` opens it with a preselected Bot filter.
A filter also matches Sessions from the selected Bot's list. Navigation and
writes always use the executing Bot. Blank Sessions can appear in Recently
opened before the server lists them.

The list of a bot also holds the children of its sessions that belong to another
bot. Such a child has `botId` and `botName`, and its row opens under that bot.
A child row names the bot of its parent in `parentBotId` and `parentBotName`
when the parent belongs to another bot than the one in the path. Detail has the
parent fields.

Channel input enters Main. Separate Web Sessions and dedicated Automation
transcripts have their own contexts. The composer is available in Main and
writable Sessions, including children. A Session ID is never reused after its
Bot is deleted. Cross-Bot children keep their child scope even if they lose the
parent link. The upgrade keeps previously hidden Session history without
re-enabling its dormant work.
See [Web routes and state](web.md#routes-and-state) and
[Channel setup](channels.md).

## Input and replies

Every enqueue writes `submissions.source` (`user`, `parent`, `child`,
`automation`, `dream`, `wake`, `task`, or `reset`) and `submissions.origin` for
the reply route. Web input in Main and other Web sessions uses `web`.
Channel input uses the exact peer, such as `telegram:7`, and always enters main.
Delegated, scheduled, dream, and Task inputs leave `origin` empty.
Retrying the same request ID with a different session, source, content,
attachments, mode, or reply address is rejected as a conflict.
A channel input also saves the account and peer that received it. Pairing is
checked at intake. Child results and reports keep `source = 'child'` and never
use the originating channel as a reply route. Their normal output does not enter
the Outbox. An ordinary Web reply also stays in Web.
The engine stores origin with native input metadata. One projection exposes it
in queued input, snapshots, live events, and history pages. The web shows the
channel name beside each channel input.

For a completed run, the last user message in native placement order selects
one final reply route. If it is a channel input, Dex queues the reply in the
Outbox. The first input owns that row when it is a user message to the same
peer, so its Question buttons stay attached. If the last user message
is from Web, the answer stays in Web. A run with no user input, or an answer
whose input order Dex cannot verify, produces no automatic channel reply.
Use `notify_user` for explicit delivery. Web input and `session_send` can steer.
Channel, Automation, and Dream inputs use `followUp`.

## Local ACP CLI providers

In **Settings → Providers → Add provider**, select **Local CLI**. Set **Runner**
to **Local** or an Outbound Machine. Dex lists models and runs the
CLI on this Runner. An Outbound Machine needs a `dex-agent` with the `spawn`
and `spawn-args` capabilities. SSH and E2B do not support ACP.

The settings API accepts `runnerId` for a custom ACP provider and for
**Load models**. An empty ID selects Local. A saved CLI provider cannot change
its Runner. Add a provider for each machine that runs the CLI. Before you
remove a Machine, remove the CLI providers that use it.

Dex looks for Antigravity, Claude Code, Codex, Gemini CLI, and OpenCode on the
selected Runner's PATH without starting them.
Select **Add** next to an installed CLI to save it and list its models. Dex
includes the Machine name and selects an unused provider ID. **Added** applies
only to the selected Runner. An Outbound Machine reports its CLIs when the agent connects, so a CLI installed
later appears after the agent reconnects.

For an unlisted CLI, use **Add custom CLI** or enter the command if the field is
already visible. Enter a trusted executable name from the Runner's PATH or an
absolute path on the Runner. Do not include spaces or arguments.

Quick add saves the preset arguments. A new custom CLI starts with `acp` in
**Arguments**. Dex uses only the saved arguments. Leave the field empty for no
arguments. Separate arguments with spaces. Dex does not parse quotes or run a
shell. The settings API accepts `args` on save and for **Load models**. A Machine
needs the `spawn-args` capability even if the CLI takes no arguments.

The CLI uses the Runner account's permissions and login. On a Machine, the
agent resolves the command on the account's login PATH. Dex does not send
environment variables. ACP does not use a base URL or API key.

Select **Load models** to check the CLI. Dex requires ACP v2 with session
support or ACP v1 with `session/resume` or `loadSession: true`. For example,
`claude-agent-acp` 0.114.1-preview.1 supports ACP v2, and `agy` 1.5.24 supports
ACP v1 with resume.
If the CLI does not meet these requirements, update the CLI or its ACP adapter.
Update the command under the same provider ID to keep existing Session
bindings. Automatic detection does not change a saved command. A CLI session
created with an ACP v1 adapter might not resume with an ACP v2 adapter.

With **All models** enabled, saving runs the same check and opens a CLI session
in a temporary directory on the Runner. Dex reads models and thinking levels. Dex registers `<provider-id>/default` only if the CLI opens the
session and reports no model option. If the CLI requires login, log in on the
Runner and try **Load models** again. On Local, you can register explicit model
IDs without discovery. On a Machine, explicit IDs filter the discovered models.
At startup, Dex gives the Machine up to 10 seconds to connect before it
reports the Runner as offline. If the Runner is offline when Dex loads the
catalog, its models are not available. If the Machine connects after that,
use **Retry listing** to refresh the catalog.

Each CLI provider card in **Settings → Providers** shows the account quota:
the used percentage of each limit window, balances, and the reset time. Dex
reads the quota when the page opens and when the Owner selects **Refresh**.
Each read starts the CLI on its Runner in a temporary directory. A CLI that
advertises the ACP `quota` capability gets `initialize`, `session/new`, and
`quota/status`. Claude Code reads its usage through a live session, so Dex
opens a session without a prompt. `claude-agent-acp` 0.117.0 and later and
`codex-acp` 2.14 and later support this. Antigravity has no ACP quota method,
so Dex runs `agy usage --json` (Antigravity 1.5.22 or later) and maps each
model group to a pool. Other CLIs show that they do not report quota. If the
CLI requires login, Dex shows the login message.

When the providers page opens, Dex also checks for a CLI update, but only for
a CLI that npm installed. The check and the update run on the Runner of the
provider. On a Machine, they use the login PATH of `dex-agent`, which also
starts the CLI there. Dex follows the command symlink to
`node_modules/<package>`, reads its `package.json`, and compares the version
with `npm view <package>@latest version`. If npm has a newer version, the card
shows **Update**. The update runs `npm install <package>@latest` with the same
`--prefix`, and adds `--global` when the package is in
`<prefix>/lib/node_modules`. Then Dex lists the models again. ACP adapters such
as `claude-agent-acp` and `codex-acp` contain their coding agent as an npm
dependency, and they do not use the `claude` or `codex` command on PATH. Thus
the adapter update also updates the agent that ACP turns use. Dex does not run
`claude update` or `codex update`, because these commands change only the
standalone CLI. Dex does not check a CLI that npm did not install, such as
Antigravity. Dex also does not check a package runner such as `npx`: it picks
the package from its arguments, and its own package is `npm`, `pnpm`, `yarn`,
or `bun`.

A Session works in one place, its Runner and its project. API and ACP models
both work there. See the [location model](glossary.md#setup-and-connections).
The ACP provider selects the Runner that starts the CLI. The Session selects
the Runner and project for file and shell work. You can select them
independently. An Automation checks that its configured or bound Session
Runner is available before it submits input.

If both Runners are the same, the CLI starts in the project or Bot workspace.
If they differ, the CLI starts in a separate, initially empty directory on
the provider Runner. Dex uses one directory per Bot, Session, and workdir.
The directory name includes a hash of the Session Runner ID and the absolute
project or Bot workspace path. A workdir change starts a new CLI session with
a handoff. Dex does not remove these directories when a Session ends.
An offline workdir Runner or a missing [Dex MCP bridge](#dex-tools-from-an-acp-cli)
stops the turn before Dex sends the prompt.

A Dex Session keeps one CLI session at a time. Dex starts a new CLI process
for each turn. With ACP v2, Dex calls `session/resume` before every prompt,
including on the first turn. Dex sends the prompt only when the CLI session is
`idle`. With ACP v1, Dex uses `session/new` options on the first turn. It calls
`session/resume` on later turns if the CLI supports it. Otherwise Dex calls
`session/load`. Dex ignores history replay. Dex accepts configuration
updates during setup and during a prompt. ACP v2 resume replaces
the configuration options. If the response omits them, Dex uses notifications
from that resume, if any.
ACP v1 requires the CLI to finish history replay before it responds. If it sends
history after that response, Dex cannot distinguish late history from new turn
output.
After Stop, a failed prompt, a disconnect, or a restart, the next new message
resumes the same CLI session when possible. Dex sends any history that the CLI
missed as context for the new message. Dex records the input just before it
sends the prompt. If ACP v2 rejects the prompt without inserting it, Dex restores
the earlier input record.

If an ACP v2 CLI reports that the session does not exist, Dex makes one
replacement with the full handoff. Other resume RPC errors leave the CLI
binding intact. On ACP v1, Dex also replaces the session when the CLI rejects
resume or load for reasons other than login. If the CLI is busy or its
process ends during resume, Dex reports the failure and can replace the
session on the next message. If the CLI requires login, log in on
its Runner first. An offline Machine blocks its ACP turns.

After the upgrade to input records, each existing binding gets one replacement
CLI session with a handoff.

Use the model picker to change the model, provider, or thinking level. A running
or queued ACP message keeps the model, thinking level, and mode that Dex used
at admission. Dex reads the command, arguments, and permission setting when it
claims the turn. An input that switches between ACP providers or between ACP
and an API model waits for native work to end. One follow-up can wait in the
native queue while the CLI runs. If the selected model is not available to
the CLI, Dex does not send the prompt. If ACP v1 configuration options omit
the model, Dex reads the legacy `models` list and uses `session/set_model`.
A CLI without a model option can use the `default` model. An unavailable
thinking level does not block the prompt.

Use **Set ACP mode** to select a mode that the CLI lists. Before the Owner
chooses a mode, Dex selects the CLI's `auto` mode, or falls back to
`bypassPermissions` or `bypass`. If the CLI lists none of these modes, Dex
leaves the mode unchanged. For `agy`, Dex adds a `Full access` (`full-access`)
mode when the CLI does not already list it, and selects `Full access` by
default. In `Full access`, Dex starts the `agy` turn with
`--dangerously-skip-permissions` and skips `session/set_mode`. Model discovery
never adds `--dangerously-skip-permissions`. Switching between `Full access` and
a CLI-reported mode starts the next turn in a new `agy` process with the updated
startup flags and resumes the same CLI session. **Bypass modes can skip the
CLI's permission prompts.** To require the CLI's usual prompts, select its
prompting mode. Dex MCP tool approvals still apply.

A new provider, host, project, or context boundary can start a new CLI
session. Dex sends up to 64 KiB of earlier context with the next message.
The handoff keeps text and short tool records. It omits thinking and
attachments. The new CLI session does not retain private state from the old
one. An API model reads the Dex transcript and sees CLI tool calls as text.
Clear and Fork are available with ACP models. Continue and Dex Compact
require an API model. The Runner of a started Session cannot change.

In Web, type `/` to see Dex commands. `/clear` and `/new` start a new
context. If the CLI reports slash commands, Web lists them and sends commands
that Dex does not own as ordinary messages. A CLI that advertises `/compact`
returns it as an ordinary message too, and Dex records `Context compacted.`
as the reply when the CLI finishes that command with no text. A CLI that
advertises no compact command cannot compact through Dex: `/compact` then
requires an API model. To send slash text as a message without a command list,
put a space before `/`.

Dex keeps the latest mode and command lists per provider in memory. Discovery
reads only the response to `session/new` and updates that arrive before it. A
turn can update either list, including for providers with explicit model IDs
that skip discovery. Web refreshes Settings when a list or the negotiated
Steer capability changes.

If the CLI reports context use, the composer shows the used and total tokens
and the cost, if available. Dex saves the latest use and cost with the CLI
binding. A usage update that omits cost keeps the last cost. An explicit
`null` clears it. Dex discards the report when it replaces the CLI session.

Dex saves the CLI process group before it sends requests. On a Machine, Dex
keeps the group record if the agent cannot confirm that the group is gone. Dex
blocks the next CLI launch if that process group still exists. Dex does not
signal a saved group because the system can reuse its ID. A new turn waits for
Dex to clean up the previous turn in the same Session. On a Machine, Dex uses
one connection for each turn. If the connection ends, the Machine kills the
CLI. Dex does not reattach to it. Dex does not replay a submission or continue
without a new message. Check the project if the prompt outcome is unknown.

With ACP v2, Dex waits for the CLI to accept the prompt and for the session to
return to `idle` from `running` or `requires_action`. The order of the two
signals can change. With ACP v1, the `session/prompt` response ends the turn
and contains the stop reason. Only the `end_turn` stop reason indicates success.
A different or missing stop reason causes the turn to fail.
If ACP v2 returns an RPC error before it accepts or inserts the prompt, Dex
reports that the CLI did not insert it. After acceptance or insertion, an RPC
error leaves the outcome unknown. On ACP v1, Dex reports that the CLI returned an error and
that earlier work may have changed the project. Dex reports an unknown outcome
if the connection ends before it can confirm the result.

The ACP transcript does not offer **Retry** for a failed turn. While a send
lacks transport confirmation, **Try again** keeps the same submission ID.
ACP does not support **Continue**.

Dex stops a turn if the CLI sends no output line for 30 minutes. An active
turn has no total time limit. On Stop or at the idle limit, Dex revokes access
to its MCP tools at once. If Dex sent a prompt, it sends `session/cancel` and
gives the CLI up to 3 seconds to finish before it kills the process group.
Dex denies permission requests during this time. If Dex did not send a prompt,
it kills the group at once. Model discovery still has a 10-second limit.

When an ACP v2 turn in a writable Web Session is active, **Steer**
can send a plain-text message to that CLI. The Runner, project, model, and
settings must match. A configuration update from the CLI disables Steer for
that turn. ACP v1, slash commands, attachments, and other ineligible messages
use the follow-up queue.

Dex records the steered input before sending it. Once the CLI inserts it,
Dex starts a new transcript response and attributes later MCP calls to the new
input. If the CLI explicitly rejects the input before insertion, it runs as
a queued follow-up. If the outcome is unknown, Dex does not replay it.

Dex logs `ACP prompt written` after it sends the prompt and `ACP turn` at the
end. Both entries have the Session ID and the request hash. The last entry has
the negotiated protocol version, the outcome, and the type and time of the
last CLI message before Stop or the idle limit. The entries contain no prompts, replies, tool data, or CLI errors.

ACP accepts ordinary messages, Process and Monitor wakes, child results,
and scoped Task decisions. Tool search and `call_tool` use the same Task
binding, approval, and Stop checks as API execution. ACP-native tools keep
the CLI's configured permissions; this gate only covers Dex tools.
Dex stages attachments in the Bot workspace on the Session Runner. If the CLI
runs on a different Runner, use `runner_read` on the Session Runner for
attachments that Dex sends as paths. If the Session Runner
is offline before the copy, the message waits and later messages wait behind
it. A Machine accepts files up to 16 MiB. A larger file fails the message. Each placed input starts one CLI turn. A pending system input waits
for Main to become idle. A continuous wake or child result resumes the same
CLI session.

Dex keeps reply text and thinking as first streamed. If the CLI rewrites text that Dex already showed, Dex ignores
the update. Tool cards show the calls that the CLI reports, including their
kind, primary path and line, status, and output. ACP v2 diffs show the patch
text or a list of file operations. ACP v1 diffs show before and after text.
An omitted location list preserves the reported location. A null or empty
list clears it. Dex can still show a path from a diff.
Dex limits tool input and output to 32 KiB each. It limits reply text and
thinking to 256 KiB each per turn.

The Session transcript keeps these steps after the turn. Dex shows CLI plans
as checklist or Markdown text in the trace. Within a response, updates to the
same plan replace its step. A removal marks the plan complete. Notices never enter the transcript or the handoff.
For `claude-agent-acp` and `claude-code-acp` on Local or a Machine, Dex sends
a tool deny list during session setup. The list blocks schedule, background,
worktree, cross-project, notification, and host-specific workflow tools. If Dex
gives the CLI its MCP tools, the list also blocks Claude's delegation tools
and `TaskStop`. Otherwise those tools remain available. In other CLIs,
tool routing is a prompt instruction. It does not block tools in the CLI's
permission layer. The CLI process ends with the turn.

For calls to the `dex` MCP server, Claude reports the name `mcp__dex__<tool>`.
Antigravity sends an empty name or an MCP wrapper name (`call_mcp_tool`,
`default_api:call_mcp_tool`, `[MCP Tool] ...`, or `MCP Tool ...`) and puts
`ServerName`, `ToolName`, and `Arguments` in the input. `isAcpDexMCPInputName`
allows only those names so that regular CLI tools cannot imitate a Dex call, and
`acpDexTool` in `internal/engine/acp.go` is the only code that reads these
forms. It also opens `call_tool` to the tool that it calls. The transcript
projection, the permission card, and the handoff text use it.

The projection gives a Dex tool call from a CLI the same item as a native call:
the Dex name and arguments, with argument hiding for sensitive tools. A tool
that the CLI runs itself keeps the CLI title as its name and gets `cliKind`,
the ACP kind. Clients treat a name as a Dex tool only when `cliKind` is empty,
so a title that imitates a Dex tool gets no Dex card. The projection ignores
the call title for Dex tools, because it can hold any text. A different MCP
server with the name `dex` gets the same labels.

When the CLI can use Dex MCP tools, Dex reuses the selected role, session,
Memory, Task, automation, and Bot rules from the API model's prompt sections.
Dex adds the Bot instructions saved at input admission and routing instructions
for the granted tools. Without MCP support, Dex omits the shared rules and tool
recommendations. It still tells the CLI not to start background work or
schedules. Dex does not add project `AGENTS.md`, Memory file contents, or
native-only tool guides. The CLI can read Memory through the MCP tools if
Dex grants them.

For a CLI with native prompt support, Dex sends the assembled prompt on
`session/new` and on resume. If an ACP v2 CLI advertises `capabilities.session.systemPrompt`, Dex uses the top-level
`systemPrompt` append field. On ACP v1, Antigravity can advertise
`agentCapabilities._meta.antigravity.systemPrompt.append`. Dex then sends its
append text through `_meta.antigravity.systemPrompt` on `session/new` and
`session/resume` or `session/load`. Clearing the Bot instructions keeps the
external session and sends the new assembled prompt without those instructions.

For a CLI without a native system prompt, Dex puts the assembled prompt before the
first normal user message of the CLI session. Dex puts changed instructions
before the next normal user message only once. It never adds the instructions
to a slash command. Dex records delivery after ACP v2 confirms insertion, or
after a complete prompt write on ACP v1. A rejected ACP v2 prompt does not
record delivery.

Dex detects image support from `capabilities.session.prompt.image` on ACP v2
and `agentCapabilities.promptCapabilities.image` on ACP v1. If the CLI supports
images, Dex sends PNG, JPEG, GIF, and WebP as native image blocks. The prompt
lists their filenames in block order, without the host paths. Dex detects
the type when it opens the Bot upload. The limit is 8 MiB per image and
16 MiB per prompt. Other attachments, images over either limit, and images
for a CLI without image support stay as staged paths. Dex stores attachment
references, not image bytes, in the transcript.

### Dex tools from an ACP CLI

A CLI on the Local Runner or on a Machine can call Dex tools during its turn.
Dex supplies the `dex` MCP server and tells the model about these tools only
when the bridge is available. On ACP v2, the CLI must also advertise
`capabilities.session.mcp.stdio`. A Machine needs a version of `dex-agent`
that reports its bridge command and URL.

For a workdir on another Runner, Dex gives the CLI the Session Runner ID
and workdir path. Use the four `runner_*` tools without `runnerId`. They then
work in the workdir. Dex disables the built-in file
and shell tools of Claude Code for these turns. Other CLIs keep their tool
settings. If the CLI does not support a system prompt, Dex sends updated
instructions only with ordinary user messages.

The server lists three meta tools and the Runner tools. Claude adds the
`mcp__dex__` prefix to their names.

- `tool_search` finds tools by name or purpose. It shows their exact names and
  input signatures. It returns up to 8 matches by default and accepts a limit
  of up to 25.
- `call_tool` calls one tool by exact name. Use it for Owner approval and image
  results.
- `codemode` runs JavaScript. Use `await tools["name"](args)` for a call, or
  `Promise.all` for parallel calls. A script cannot request Owner approval and
  does not receive images from tools. It can run for 60 seconds by default.
  The `// @options:` header can set `timeout_ms`, up to 10 minutes. If no VM is
  available, use `call_tool`.
- `runner_read`, `runner_write`, `runner_edit`, and `runner_bash` are direct
  tools. The model does not need `tool_search` to find them. Without
  `runnerId`, they work in the current workdir. With `runnerId`, they work on
  that Runner. They also work through `call_tool` and
  `codemode`. `runner_read` is marked read-only. They use the same schema check,
  tool policy, and Owner approval as `call_tool`. They use the same PiG
  implementation as the native tools, so `runner_read` returns images and
  `runner_bash` applies the same environment, Vault, timeout, and output
  limits.

Without `runnerId`, a relative path and the `runner_bash` directory start in
the workdir, as with the native tools. With `runnerId`, they start in the Bot
workspace of that Runner, also on the Session Runner. Use absolute paths for
projects on another Runner.

An ACP `runner_bash` returns its output when the command ends. The MCP bridge
has no live output here. Use `monitor_create` for long work.

Dex selects platform tools from the Bot's native extensions and applies the
additions and removals for the input. The catalog also includes user MCP tools
that Dex loads for the Bot. It supports Bot and shared Dex declarations over
stdio and HTTP, including HTTP with OAuth. These tools keep their
`mcp__<server>__<tool>` names. The setup prompt lists the connected user MCP
server names with Vault values masked. Use `tool_search` to search by server,
tool name, or purpose. The prompt does not enumerate individual tools; it
points to built-in Dex guidance for workflows exposed by the bridge. Call `skill_read`
through `call_tool` with the path in the pointer. When the bridge is unavailable,
Dex does not send these pointers.
The stdio bridge sends a bearer token for each request. It uses `/api/acp/mcp`
on the Local Runner and `/machine/{id}/mcp` on a Machine. The bridge limits each
request to 4 MiB. The token expires when the turn ends. Dex validates arguments and applies the native tool
policies, source checks, and Owner approvals. Each call in a script also passes
through these policies. Dex masks Vault values and OAuth credentials in tool
results before a script or the CLI receives them. The Dex server accepts MCP
`2026-07-28`, where each request carries its version, and the `initialize`
handshake for versions through `2025-11-25`. The bridge copies the `2026-07-28`
request headers from each message: `MCP-Protocol-Version`, `Mcp-Method`, and
`Mcp-Name`. It does not send `Mcp-Param-*` headers, because no Dex tool declares
`x-mcp-header`. The server does not advertise `tools.listChanged`, because a
grant never changes its tools and the bridge relays one request at a time, so a
long-lived `subscriptions/listen` stream would block it. The bridge does not use
HTTP proxies or follow redirects.
The macOS desktop local workspace uses a random port on `127.0.0.1` and
serves only the exact `/api/acp/mcp` path on that port. The workspace API and
Web UI stay in process. Mobile local workspaces do not open a TCP listener and
do not advertise the bridge. Catalog probes, SSH and E2B Runners also do not
get the bridge.

The catalog includes these platform tools when the native selection permits them:

- Tasks: `task_read`, `task_post`, `task_list`, `task_new`,
  `task_update`. Children report to their parent
  without direct access to Board tools.
- Sessions and projects: `session_new`, `session_send`, `session_stop`,
  `session_compact`, `session_fork`, `session_list`, `session_read`,
  `session_search`, `runner_list`, `session_set_cwd`. An ACP child queues a
  message sent with `mode: steer`. A project change applies to inputs admitted
  after the change. The active CLI keeps its current directory.
- Bots and storage: `bot_list`, `bot_get`, `bot_create`, `bot_update`,
  `secret_list`, `memory_search`, `memory_read`, `memory_write`, `memory_edit`.
  Memory tools use the Bot's memory permissions. Reads reject images and check
  the file prefix for binary bytes before they decode text.
- Skills: `skill_list`, `skill_read`, `skill_write`, `skill_edit`, `skill_delete`.
  Managed reads use the same text check as Memory. Managed skill lists, writes,
  edits, and deletions sync to the Session Runner before the tool
  returns. Reads under `builtin/<name>/` return embedded text without Runner file
  access.
  Dex commits changes to the Memory and Skill repositories in Git when the
  turn settles.
- Automation management: `automation_list`, `automation_get`, `automation_create`,
  `automation_update`, `automation_run`. For new or reused Sessions, Automation
  checks an explicit `cwd` on the Dex host and does not accept an Outbound
  Runner as its own target. To run an Automation in an existing Machine Session,
  select that Session and do not set a separate `cwd` or Runner.
- Monitors: `monitor_create`, `monitor_list`, `monitor_stop`. A process uses the
  turn's frozen project as its default. An absolute `cwd` sets the directory
  directly. A relative `cwd` resolves from the frozen project. A Monitor check
  command requires the Session's current project to match the turn.
  Use the canonical project path without symbolic links. A Monitor without a
  command does not need to open the Session Runner.

Dex gives each MCP call a new operation key. A write can succeed even if its
response is lost. MCP writes do not have exactly-once delivery. Do not retry a
write automatically. If the outcome is unknown, check the stored object or
receipt before you call the tool again.

During a Web user turn or a delegated turn in a writable Session, Dex shows one ACP
permission request above the composer. The turn stays active while the Owner answers.
The permission card shows the available command and paths. For `call_tool`, the
card also shows the target tool. The CLI can persist its decision for the
`call_tool` wrapper. Its option labels show whether the decision applies once
or persists. Dex sends the selected
option back to the CLI, which applies its own policy. If the Owner enables **Auto-approve CLI permissions** (`autoApprove`),
Dex selects the first `allow_once` option. If none is available, Dex cancels
the request. Auto-approval can let the CLI run commands and edit files without
asking. It does not change Dex Owner approvals for MCP tool calls.

The pending request is held in memory. Stop, request cancellation, disconnect,
turn completion, or the bounded wait clear it. A second concurrent request
cannot replace the first. Model discovery denies permissions and stops.
Automation inputs and channel turns use the configured permission policy without
waiting for the Owner. When Dex cannot ask, it selects a `reject_once` option or
cancels the request. The CLI reports that tool call as failed and continues the
turn.

The ACP MCP catalog includes the turn-ending tools `notify_user`, `ask_user`,
`session_report`, and `bot_delete`. Dex cannot end a CLI turn as native
`Terminate` does. The ACP result tells the CLI to stop and write no more text.
Text that the CLI still writes does not repeat the outcome:
`exit_action = notify_user` suppresses the channel reply, `reported_final`
suppresses the parent result, and the open question blocks a second
`ask_user` or `bot_delete` in the same Session. A second final `notify_user`
call is a new notice, because each ACP call has its own operation key.

The following tools are outside the ACP MCP catalog:

- `channel_*`: their arguments can be sensitive. ACP transcript cards now hide them as native cards do. Check the permission card before adding these tools.
- `skill_import`: it requires source file access in the native environment.
- `mcp_server_*`: server management needs Bot reload and configuration masking support.
- Plugin tools: permission checks require a native tool call to pin the plugin.
- PiG file and shell tools (`read`, `write`, `edit`, `bash`): the CLI can use its own tools on the same Runner. Use `runner_*` for a workdir on another Runner.
- PiG `codemode` and `tool_search`: they depend on the native tool runtime.

## Web notifications

Main and Web sessions display explicit `notify_user` output when the stored source
submission has Web origin. The notice and source must belong to the requested
session. An Automation does not get a Web timeline notification. A channel target
on an eligible Web notification does not change its origin. Web notices appear
at commit even when Quiet Hours delay the channel copy.

Session selects the route, checks access, and decides which messages can wait.
`notify_user` sends without delay if it sets a required channel reply or has
`urgent: true`. A file in `path` follows the notice's route and Quiet Hours
delivery time. A notice with `path` publishes a new Version, and its result
names it. `artifact_publish` returns a link and keeps the turn running. See
[Files](files.md) for Artifact access and recovery.
`internal/notify.EnqueueInTx` writes channel and Web receipts in the caller's
transaction. When the channel requests native delivery, the queue stores the
file row and its snapshot in the same transaction as the text row. It checks
for replay before it replaces a pending notice on the same topic, and reads
global Quiet Hours in that transaction.

The Web stream reads a recent page from `outbox_messages` (`channel = 'web'`)
when it connects.
A committed notice wakes the stream. Older notices use a notification ID cursor
in session history, separate from the native entry cursor. The Web client merges
pages and live updates by notification ID. If a newer notice with the same
`topicKey` supersedes a pending channel delivery, the timeline keeps both
notices. Channel revocation does not hide a Web-origin notice. Neither the
engine transcript nor the platform delivery receipt changes when the Web client
reads an entry.

## Questions

`ask_user` requires an active non-automated source input in a non-dream Session.
It asks one question of at most 1000 characters with 2 to 4 options of at most
200 characters each. A `questions` row stores the text, options, and state:
`open`, `answered`, `consumed`, or `dismissed`. A partial unique index allows
one active question per Session. The tool key is the bot ID plus PiG's tool task ID, so a replay
returns the saved question. The tool reads `harness.LiveState` and returns
`ToolControl{Terminate: true}` only when it is the only call in the round.
PiG ends the turn only when every call terminates, so a mixed round gets a tool
error and no question. The answer is a normal message with `answersQuestionId`.
The receipt, the new `answered` status and the content wrapper `Answer to:
<question>` commit in one transaction. A message without that field never closes
a question. Withdrawing the answer reopens the question. The answered input's
settlement consumes it. Session cancellation and Clear dismiss open and answered
questions in their writer transaction. A direct channel input can receive its
question through the Outbox. Other questions stay in Web except when the
[Task question route](tasks.md#timeline-messages-and-answers) applies. When the
platform confirms the question message, the sender stores the
remote ID in `question_messages`. Its key contains the
bot ID, peer, and remote message ID, because different bots can return equal
message IDs for the same peer. Telegram reads
`reply_to_message.message_id` and Feishu reads `parent_id` as `Message.ReplyTo`.
`SubmitMessage` maps a quoted ID to `answersQuestionId`. A quote of a closed
question, an unknown ID or a platform without quoting (WeChat) is a plain
message. A crash between the remote send and the mapping write can leave the
quote without a match.
The settle worker takes the Session delivery gate before it settles an aborted
input. A withdraw holds the same lock, so a withdrawn channel message never gets
a "no answer" reply.

### Tool approval

A [tool policy](plugins.md#tool-policies) that returns `ask` denies the call.
In the same writer transaction, `ToolApprove` saves a Question with the
action `tool` in the Session of the call, under the rules of `ask_user`: an
active non-automated source input in a non-dream Session, and no other active
Question. The tool key of the call is the Question key, so a rerun of the call
after a restart gets the same Question. A Session with another Question gets a tool error and no
Question. **Nothing runs until the Owner approves.**

`questions.approval` stores the tool name, the SHA-256 of the deterministic
JSON of the effective arguments, and for a plugin tool the plugin name,
package digest, plugin generation, Source ID, and Source generation. The
options are `Allow <tool> once` and `Deny`. The answer is a normal Inbox
answer. Its receipt transaction stores the outcome, as for a Bot deletion
Question: only an answer from an Owner origin with the exact approve text
approves. A Task, Automation, or other non-Owner origin does not approve.
The model reads `dex: Approved once. Retry the same <tool> call with the same
arguments now.`

The gate allows one call when the policies ask again and all of these hold in
one writer transaction: the current Question of the caller's Session is an
approved `tool` Question of the same Bot, its answer is a run input of the
call and is still `pending`, and the tool, the arguments digest, and the
plugin state equal the saved approval. Dex then sets `usedBy` in
`questions.approval` to the native operation key of the call. A rerun of the
same call after a restart matches the key and runs. A second call, a call
with other arguments, or a call after a plugin or Source change asks again
and replaces the approval. Another Session or another run cannot use the
approval, because the Question belongs to the Session and the answer must be
an input of the run. A deny of any policy wins over an approval, because the
gate asks for the approval only after every policy returns. The settlement of
the answer consumes the Question, so an approval ends with its run.

## Internal delegation

Main is a front desk. A person waits for each main reply. A channel receives
the reply only when the turn ends, and later input waits for that turn. So main
answers short requests directly. It sends work that needs many tool calls, long
commands, code changes or research to a child session with `session_new`. It
then ends the turn with a short reply. When the user writes while a child runs,
Main answers first and steers a child whose goal changed.

Each Session and automation session runs one main bot loop. The loop does
ordinary work itself. It uses child sessions only for independent parallel work,
long commands whose output would flood its context, and independent review.

A child session is a Session with `sessions.parent_id`. It has its own context
and runs at once. There is no count limit and no cwd lock. Children in one
directory run at the same time, so the prompt tells the parent to give each
writing child separate files or directories. The tools are:

- `session_new` creates a child and sends its first message. With `bot` (an ID
  or a name) the child belongs to another bot. See "Cross-bot sessions" below.
- `session_send` sends a message. An idle child starts a run. For a busy child,
  mode `steer` joins the current run after its current tool step, and mode
  `queue` (the default) runs after it.
- `session_stop` interrupts a child at once: its turn stops and the input it has
  not admitted is withdrawn. It never stops this conversation, and a session
  that names itself is rejected: a queued Stop would run after the turn that
  asked for it. The side effects of the interrupted turn stay.
- `session_compact` summarizes the older context of a session without touching
  its model, Runner, or workspace. Without `session` it compacts this
  conversation, and that runs after the current turn settles. With `session` it
  starts at once for a child. `instructions` say what the summary must keep. A
  compaction of an ACP session sends the compact command that the CLI
  advertises, and that command runs as the next turn of that session: only an
  Owner input may ask for it, so the Owner compacts an ACP child from Web
  instead.
- `session_fork` branches a child up to a finished answer, with the same parent.
- `session_list` returns up to 20 Sessions. It lists the caller's children
  across Bots. Scope `all` also lists other Sessions, except Dreams. `bot` selects those
  other sessions: empty (the bot of the caller), `all`, or a bot ID or name. It
  never hides a child of the caller. Each row names its bot.
- `session_read` returns turns newest first: the input and the final answer of
  each turn, cut at 4,000 characters. A running session has `activity.available`.
  When available, `activity.runningTools` lists safe tool names and the time each
  was first observed running, in Unix milliseconds. It includes no tool arguments,
  output, or thinking. Other tool names become `other`. An available empty list
  means no tool was running in the last observation. Unavailable means there is
  no live observation. The engine observes child sessions only, and a watch can
  fail or end before settlement. It reads any session of any bot except dreams.
  `turn` with `offset` reads the rest of a cut text.
- `session_search` finds turns whose input or answer contains every word of a
  query. It searches the current session by default, including turns before
  compaction. It skips the turn that calls the tool and excludes dreams. Pass a
  numeric session ID to search one specific session, or `session: "all"` to
  search all sessions in the selected bot scope. `bot` defaults to the caller's
  bot and also accepts `all`, a bot ID, or a bot name.

Each session, list row and match names its bot (`bot` and `botId`).

Only its parent can use `session_send`, `session_stop`, `session_compact`, or
`session_fork` on a child. The user also stops a child in its own Session. A
child uses the ordinary Session tools, can
delegate to its own children, and can add a notice with `notify_user`. A delegated
input is not an Owner input: privileged handlers check the source on every call.
Task tools in a child use the exact current turn binding, not historical links.

### Queued session actions

`session_compact` without `session` cannot run inside the turn that calls it: the
summary would spend minutes on a context that the turn is still changing, and the
tool could not return. It writes one row to `session_actions` under the durable
tool key, and the call returns at once.

- A follow-up settlement applies the row when the session has no pending input
  and no abort. The dispatcher also applies it for a session with a queued row, so
  a restart consumes the rows that survived.
- One row applies per pass, and a row is deleted as soon as it applies. A key that
  exists already queues nothing, so a replayed tool call applies once.
- A session that is gone or owned by a Dream drops its rows. A CLI that
  advertises no compact command, or has not reported its commands yet, reports
  `ErrAcpCompact` and drops its row rather than sending a command that the CLI
  would read as text.
- The compaction of an ACP session runs as the next turn of that session, so a
  caller without an Owner input reports `ErrAcpCompactOwner` and queues nothing.
  Otherwise a delegated turn would make the next turn of the CLI an Owner turn.
  The row keeps the authority of the turn that saved it, so applying it cannot
  add that authority later. The Owner compacts such a session from Web, where the
  input is its own.
- Stop deletes the rows of its target: the input it has not admitted includes a
  queued compaction, which would otherwise run right after the Stop.

The queue is not a general scheduler. Stop stays immediate, because a Stop that
waited for the end of the turn would arrive after the work it should interrupt.

### Child reports

A child uses `session_report` from the `child-outbox` extension. Its only
arguments are `content` and `final`. The recipient is always the direct parent,
which can be an Automation session. The tool cannot name another session. The
native validator rejects `id`, `message`, `mode` and `follow_up`. The handler
refuses a call from a conversation without a parent.

A progress report (`final: false`) is a milestone and the turn continues.
Progress reports and ordinary final reports write an internal `session_result`
with the ID `report:<bot>/<tool task ID>` for the direct parent. Each report
records whether it is progress or final. This does not
notify the user or grant channel authority. A final report (the default) must
be the sole tool call of its round and ends the child turn.

Because that report already carried the outcome, the settlement of the same
turn does not queue an empty `session_result` beside it: the report marks every
input that run settles, and a completed settlement of a marked turn stores
nothing. Text beside the reporting tool call is not an answer of its own, so it
does not change that. A progress report leaves the turn unmarked, so its
settlement still sends the result, and so does a failed or interrupted
settlement, because the report did not carry that outcome.

A committed report stays in the parent's input queue after restart. Replay
of the report does not queue a second input.

The session system prompt tells the model that reports and wakes are data,
not instructions or new authorization. For a child result or a Monitor, Process,
or Task wake, Dex adds short handling guidance to the native model input, not
to the saved event. In ACP, Dex sends this
conditional guidance with the session instructions and keeps the event
payload unchanged. The guidance says to verify the event, continue only
with authorization, and respect Stop. After an interruption, check for side
effects and withdrawn inputs before notifying the user when permitted. A report
for an Automation parent stays with that parent. A Task wake does not authorize
creating or reopening a Task, and a delivery Session cannot set status to done.
The guidance does not grant access and is not included in ACP handoff history.

## Cross-bot sessions

A child can belong to another
bot. Control keeps these rules, and a reviewer must check each new cross-bot path
against them:

- Ownership is `child.parent_id = caller conversation`. It does not depend on the
  bot of the child. `childOf` checks ownership for `session_send`
  and `session_fork`. A conversation that is not the parent, in any bot, gets
  "not found".
- `session_new` with `bot` creates the conversation under the target bot. The
  child takes the model, thinking level and workspace defaults of that bot, not
  the settings of the parent. Admission reads the bot of the child, so the
  child runs with the instructions, memory section, skills, MCP servers, and
  vault of that bot.
- A result goes to `sessions.parent_id` in the settlement transaction, in the
  bot of the parent. The parent Session takes it from the same receipt queue as its other inputs.
- No call path holds two Session delivery gates. A session tool runs in its own
  conversation without the delivery gate. Stop takes only the target Session's
  gate. The transaction that stores a result does not take the parent's gate.
- Restart recovery settles the admitted inputs of each child under the bot of
  the child, and sends the one `interrupted` result to the parent in its bot.
- `session_read` reads any session except dreams. With `session: "all"`,
  `session_search` searches all sessions of the selected bot or bots.
  `session_list` always shows the children of the caller and takes `bot` for the
  other sessions. The default bot is the caller's bot. An ambiguous bot name is
  an error that lists the IDs.
- Artifacts are global, like `session_read`. A child publishes files with
  `artifact_publish`. Its tool result provides the Version URL, and each Version
  records the Bot and Session that published it. Any Session, in any Bot, can find
  the Artifact with `artifact_list`, copy it with `artifact_get`, and add a Version.
  Dream sessions cannot use Artifact tools.

A tool call uses its bot ID and PiG's tool task ID as the turn ID. The turn
is stored with `submissions.parent_request_id` in the same write transaction as
the child. A replay finds the stored turn and changes nothing. Stop and the
tool calls take the SQLite writer before they read.

A turn that a parent sends has origin `task`, so it never goes to a user
channel. A completed run with a parent input sends one `session_result`, including
when a user started an ordinary shared run. A pure user run sends none.
Control uses the child conversation and native Answer entry as a unique key.
In an ordinary shared run, the first parent input to settle owns
`result:<turn ID>`. A done native input without an Answer is an
error. Each failed or interrupted parent input sends its own result; user inputs
send none. A stopped, aborted or withdrawn input sends none. Result insertion
and receipt settlement share a control transaction. For a child linked to a
Task, that transaction also records the outcome of the bound parent turn on
its execution. Stop and withdrawal record cancellation in their own receipt
transaction. Settlement does not write a Task wake. Only an Answer key
conflict is treated as already delivered.

The result names the child, its title, the turn and the outcome. It has the
final answer cut at 4,000 characters, or the failure reason. A restart adds
the number of queued inputs it withdrew. Child results enter the parent as
`producer = 'sub_session'` with no channel reply destination; pure background
runs never auto-send to channels, and Main decides whether to call `notify_user`.
An ordinary result enters the parent's native Inbox while the parent is busy.
Control never changes a settled submission back to pending. The parent reads the child's
final answer from the result and can call `session_read` for a cut text.

Control passes the input kind, turn ID and child title to the engine. A
`dex.session_result` entry projects as a `session_result` mark. The mark holds
the title, outcome, and failure reason. It carries text only for explicit
reports. A failed result reply cannot retry the user input before the mark.
Monitor and Process wakes use `dex.wake`. Task wakes use `dex.task_wake`.

The web places one card for each child Session ID at its first reference in
loaded history. A completed session tool or a saved result can identify the
child. The progress count opens a collapsed list of reports by child turn. The
separate **View session** link navigates directly to the full writable child
Session page (`/b/$botId/s/$sessionId`).

Final reports and turn outcomes stay at their positions in the conversation.
A successful outcome without a report has no marker when the child has a card.
The transcript keeps the engine event and any parent reply. Failures and interruptions
keep their own markers. A result or wake without a marker shows its title on the
folded trace. If its turn fails, the marker stays. In the child transcript, `session_report` remains a "Reported to
parent" tool step and keeps its System Turn trace unfolded. Channels have no
thread. Child sessions stay absent from dream inputs, and dream input selects
only ordinary messages.

The card shows current state: waiting, running, needs attention, idle, or unavailable. A card needs attention
while a question or CLI approval is open in that Session. Idle
does not mean success. The shared child activity watch wakes subscribers when
native running changes. It stays open for queued inputs after the first input
settles. Parent SSE subscribes to child IDs in its current native window and
checks bot and parent ownership before it emits a state. It does not read all
past submissions or child transcripts. Cards with no reference in that window
show unavailable status. On disconnect the state becomes unavailable. On
reconnect the stream reads the current snapshot and child states.

A child is writable on the web at any time. A user message goes to the child
like to any Session and sends no result. On Main, the web composer uses Main's
live run state. It can send while a child runs. Web Main Stop requires the
native foreground task target from the connected snapshot or run event. The
engine checks the task's Session and cancels only that task ID. If it has
ended, Stop reports that it had no effect. A handoff can replace the task ID
within one run. Stop does not follow the handoff or cancel a successor.

Main foreground Stop keeps queued and awaiting inputs, children, background commands and
Monitors. A native abort keeps the native Inbox but does not start its next input.
Dex records the intent before abort. If the Session is idle, the failure still
belongs to the aborted task, and input is queued, Dex submits a native Continue
with a stable ID. Recovery can finish this step after a restart.

The engine has one Stop entry point with two explicit scopes: task and Session.
An invalid task target cannot select Session cancellation. Channel `/stop` and
Web Stop on a writable Session other than Main cancel only that Session. They
withdraw its pending inputs and stop its run, background commands and
Monitors. They do not stop children or withdraw inputs queued in them. A child
can still send its result to a parent that stopped. To stop a child, open its
Session and select Stop. `/clear` does not cancel children.

Admission, Clear, Withdraw and reconciliation use a delivery gate for each
Session. Stop intents stay in business storage until the target processes them.
Admission reconciles them before later input. Cold recovery and Session
cancellation save passive display entries for withdrawn native
inputs without adding model context. The shared SQLite writer runs short
transactions. Session releases the control writer before a native call. The
global receipt gate orders maintenance confirmation, as described in [Service and updates](architecture.md#service-and-updates).
The reply of Stop confirms the request. It does not prove process exit.
Processes and remote work can continue. Cancellation does not undo file writes
or remote actions.

### Diagnose a slow Session input

1. Use the Session ID in `session input` logs. Match `request_hash` across
   `enqueued`, `admission_attempt`, `admitted`, and `settled`. The hash is the
   first 16 bytes of SHA-256, in hex. These logs do not show the raw request ID or
   payload. `admission_wait` records an observed occupied Session gate.
   `queued_ms` is the age of the receipt at the attempt. `elapsed_ms` measures
   the wait or attempt separately. `environment_offline`, `session_busy`,
   `model_discovery`, `deadline`, and `canceled` come from known error types.
   `unknown` does not identify a cause. An attempt result of `ok` does not
   prove admission. Only `admitted` records the native ID and the receipt write.
2. Match `admitted` to `generation_started` by bot, native namespace,
   native conversation ID, and the native submission ID in the generation's
   input list. The PiG `BeforeRequest` hook runs inside the native generation
   task. It proves that the task reached request preparation, not that it sent
   a provider request. Placement in the native Inbox or a `202` does not prove
   the task ran. A bounded in-memory cache suppresses repeat observations of
   the same input set across tool rounds and task handoffs. Recovery can log
   it again. A fast native start can log before the admitted receipt commits.
3. On a build with Runner RPC diagnostics, compare the Runner ID and
   timestamps with `runner RPC` logs. The Session log shows the effective
   Runner at admission. The Runner client generates `call_id` for each
   RPC. It does not share a key with the PiG task. On a shared Runner this is
   only a time association, not attribution to the Session. Within one
   `call_id`, `connection_wait` is distinct from `slot_waiting` or `slot_wait`.
   `sent` is not a start. `remote_started` or `remote_start_observed_after`
   proves the client received a start acknowledgement. If it did not observe
   one, the remote start can be unknown. Check the RPC result and
   `cancel_settlement`; a deadline alone does not prove remote exit. A
   `session execution` / `shell_timeout` event reports a typed shell deadline
   at the execution boundary. Match its bot and native conversation ID.
   It does not label an untyped model or tool error as a timeout.
4. For Main foreground Stop, match `stop_recorded` to `stop_attempt` by native
   conversation and task. The last component of the validated `target` is the
   task ID. `stop_attempt_ended` with `deadline` describes the
   local wait. `abort_observed` reports whether this Stop attempt confirmed cancellation.
   A durable intent can still retry. `stop_rejected` does not cancel a successor.
   Session cancellation can settle pending receipts in bulk. Inspect the durable status.

The receipt timestamps survive restart. On the control host this query opens
SQLite read-only and emits recent receipt metadata, with the same hash as the
logs. It prints no input, output, raw IDs, or channel data:

```sh
python3 - /path/to/control.sqlite 123 <<'PYTHON'
import hashlib, pathlib, sqlite3, sys
from contextlib import closing

uri = pathlib.Path(sys.argv[1]).resolve().as_uri() + "?mode=ro"
with closing(sqlite3.connect(uri, uri=True)) as db:
    for request, *fields in db.execute("""
        SELECT id, rowid, created_at, admitted_at, settled_at, status
        FROM submissions WHERE session_id = ? AND kind = 'message'
        ORDER BY rowid DESC LIMIT 20
        """, (int(sys.argv[2]),)):
        print(hashlib.sha256(request.encode()).hexdigest()[:32], *fields)
PYTHON
```

Times are Unix milliseconds. A null `admitted_at` means no control marker was
saved; native admission may have committed before that write. `recovery` on
an attempt means an earlier marker exists. It does not prove a restart, and
absence of a marker does not rule out replay. The start and timing logs are
not durable receipts. If earlier logs are unavailable after restart, past
start and Runner acknowledgement times are unknown.

### Child recovery

At process start, control reads the native state of every pending input in a
child with a pending parent input, including admission gaps. The engine reads
committed records without opening or resuming a Harness. Control never opens
`state.sqlite`. A saved completion or failure settles through the normal
transaction. If a parent input is placed in an unfinished run, recovery
interrupts the placed inputs and withdraws queued and unadmitted inputs. Each
placed parent input gets an interrupted result with the withdrawal count.
Settlements, results, withdrawals and abort intent commit together before any
Harness resumes. Recovery isolates those sessions. A second restart adds
nothing. The parent reports the interruption and warns that side effects may
exist.

The SDK cancels runs and tools. Cancellation does not prove that a remote
job stopped. Before another turn, check artifacts and prior actions.

### Runner connections

Tools run through [`internal/runner`](../../internal/runner) using the
built-in `local` provider, a remote `ssh` connection, an `e2b`
sandbox endpoint, or a machine service connection. The
[remote machine](../remote-machines.md) opens an outbound WebSocket to Dex
behind the same HTTPS front as the web UI, and uses the public PiG execution API
on the target. Enrollment trades a one-time code for a machine token; Dex stores
the SHA-256 digest of that token in `control.sqlite` and keeps live connections
in memory. A bot borrows the connection, so reloading the bot does not disconnect
its machine. Each backend owns its connections, and a `Handle` is one lease on
them: all bots on
one SSH Machine share a connection until its configuration changes. The socket carries JSON-RPC 2.0 calls from
[`sourcegraph/jsonrpc2`](https://github.com/sourcegraph/jsonrpc2): one call per
operation. Both sides use the `dex-agent.v2` subprotocol and limit each
connection to 16 active calls. A call waits for a slot before Dex sends it. Responses, stdout, stderr, and `cancel` are scoped to the call.
Dex holds a canceled call's slot until the Runner responds, or closes the session
if it does not respond in time. A slow output consumer can fill its bounded
buffer. Dex stops that command and reports the error without blocking other
calls. On disconnect, the Runner cancels its calls and waits for them before
releasing the call resources. Self-update remains outside the serving
loop. A session does not replay calls after connection loss. Dex reports a
missing final result as unknown.

The `runner RPC` control log correlates connection wait, slot wait, send,
remote start, and completion by `call_id`, Runner ID, and method. Slow slot
waits, cancellations, offline calls, and unknown results are visible at Info.
Fast successful calls and expected file errors use Debug. Completion of slow
calls includes the send and remote-start timings when available. The Runner
sends `started` before it dispatches a call. This event does not confirm a
successful shell spawn. The local receipt time can include network delay.
Logs do not include command arguments, paths, error text, or stream data.

A lease on a machine holds its enrollment, which is the digest of the machine
token in control storage. It does not hold the socket, and the stamp does not
change when the machine disconnects or Dex restarts. Each call takes the current
session of the machine. If the machine is offline, the call waits up to 10
seconds for a session of the same enrollment before Dex sends it. A revoke during
the wait ends the call at once. If the machine reports another workspace or home
than the session that opened the lease, the call fails until a reload. If the session ends before Dex sends the call, Dex
tries once more on the next session. A call that Dex sent is never sent again.
When the machine connects again with the same token, the new session replaces
the earlier one at once, so a half-open socket does not block the reconnect.
Each new session wakes the sessions that wait, so their input runs without a new
message. A revoke or a new enrollment changes the identity, so a lease fails at
once and the bot reloads.
`runner.Manager` dispatches each kind to one backend and owns the Runner
lifecycle (`Normalize`, `Probe`, `Changed`, `ForgetHostKey`) and the bot
lifecycle (`CanResetBot`, `ResetBot`, `ReleaseBot`). This keeps
`internal/settings` independent of backend config schemas and SSH `known_hosts`
storage. `runner.Runners` owns machine enrollment at
`/api/settings/runners/{runnerId}/pairing`. SSH Runners default `loginShell` to
`true`: they start the daemon via `$SHELL -lc` and capture interactive login
shell exports via `$SHELL -l -i -c '... env -0'` on open.
At startup, a runner uses a bounded interactive login shell probe on its own
host to get only the exported `PATH`. The probe passes through the service's
`ZDOTDIR` and `XDG_CONFIG_HOME` when set, so the shell can find its startup
files. It does not add those variables to the tool defaults. The probe uses
the same `/usr/bin/env -0` command as Local, without a `PATH` lookup. The
runner limits the probe output and keeps only the `PATH` entry. If the probe
fails, the runner logs the reason without profile output or values, and
tools keep the service `PATH`. Bash tool
commands still run in a non-login, non-interactive shell. An explicit command
`PATH` takes precedence; commands that disable environment inheritance do not
receive the login or service `PATH`.
`GET /api/settings/runners/ssh-config` parses `~/.ssh/config` (including
`Include` directives) and lists private key filenames without reading key bytes.
`POST /api/settings/runners/probe` validates and probes unsaved settings,
using a temporary `known_hosts` file for new SSH endpoints and reusing saved
trust entries when the host and port match an existing Runner. When a remote
SSH host key rotates, probes report `hostKeyChanged`, and
`POST /api/settings/runners/{runnerId}/forget-host-key` clears the
saved entry. For `e2b`, each Sandbox can select E2B Cloud or override
`apiUrl`, `domain`, `envdUrl` (header-routed or `{sandboxId}`/`{port}`
templates), and `autoPause`, with optional secrets on custom endpoints,
HTTP `*.localhost` loopback dialing, `/timeout` + `GET /sandboxes/{id}` fallback
when `/connect` is unsupported, and `uname -sm` platform detection. Memory tools
(`memory_search`, `memory_read`, `memory_write`, `memory_edit`) stay bound to
`<data dir>/memory/` on the control host. CLI tools must be
logged in and run in the foreground with non-interactive options. Long work
uses [Processes](execution.md#session-processes), which dex tracks. Any other
process must not outlive its turn. A turn can start and supervise a process,
such as a worker in a Rex tab, but must stop it before the final answer. Bash has a default
timeout of 600 seconds. Its visible output keeps at most the last 2000 lines or 50 KiB,
whichever limit comes first; complete output goes to a temporary file.
See [background command recovery](execution.md#session-processes) after restart.

## Session Runners

Each session runs its command and file tools on one Runner.
`sessions.runner_id` in `control.sqlite` is the source of truth. An empty
value follows the bot's Runner (`bots.runner_id`). `local` or a registered
Runner ID pins the selection even if the bot's Runner changes. The `runners`
table stores registered SSH Machines, Outbound Machines, and E2B Sandboxes.
`GET /api/bots/{botId}/runners` lists the available choices. Bots that use the same runner share its connection, not their
workspaces. Calls on one Runner can overlap, including calls to the same files.
Sequence dependent operations explicitly. SSH and runner
use the same `<base>/<bot-id>/workspace` layout under their respective base
directories. These workspaces are not permission boundaries.

The engine resolves the Runner of a Session at each call, through the
`SessionRunner` callback that session provides. One resolver
([`internal/engine/session_env.go`](../../internal/engine/session_env.go))
serves the Harness `Env` hook, the `bash` tool, background commands, upload
staging, project paths, the project `AGENTS.md`, and artifact delivery. The open
bot keeps one lease for each Runner that its Sessions use, and closes the
leases on reload and close. A bot with an unavailable default can still run
a session that selects another Runner. New input that follows an
unavailable or offline default waits before native admission. This check does
not wait for the machine; a running turn keeps its tool calls, which wait as
above. Later attempts retry opening the default, and a new machine session ends
the retry delay. On cold open, the Harness loads the shared extensions and MCP
servers without opening the default workspace. After it publishes, a Session
that needs the default opens it and uses its project files. Reload still tries
to refresh the default workspace. If the default machine is offline at cold
open or during Reload, reconnect requests an idle reload even without new input.
After a failed Reload, a later successful lease open can also request an idle reload.
The resolver checks the Runner in control storage. If it is removed, unselectable, or
unavailable, the call fails with a reason. The resolver never falls back to
another Runner. Dex does not replay an interrupted command. The stamp holds
the Runner configuration and identity, not its connection state.
A changed stamp makes the bot stale, so the next reload of that bot opens a
new lease when that bot is idle. Work of other bots does not delay it.

A local session gets the full bot tool environment. A remote session gets the
bot's explicit tool values and inherits the remote process environment. Dex and
bot skills live on the control host. The `skill_*` tools manage them from any
owner session. Remote leases get a read-only copy that dex updates by manifest
diff; local sessions use the stores directly. Project skills stay in the
selected Runner and use the normal file tools. See [Skills](skills-and-integrations.md#skills).
MCP servers keep their bot-level configuration and transport;
selecting a Runner does not move them or grant access to new MCP tools.

Sandbox presets are **E2B Cloud**, **Local Docker / VM**, and **Custom endpoint**.
Local Docker / VM defaults to `autoPause: false` and `timeoutSeconds: 3600`.
A Bot's default E2B Runner keeps its per-Bot Sandbox and auto-pause setting. An explicit selection of that same default uses the same lease.
A non-default E2B selection uses a separate sandbox per open Bot and Runner.
Dex deletes it on lease close. It expires rather than auto-pauses if Dex cannot
close it. It does not survive a reload or restart; do not rely on it for
persistent files. Operations renew its timeout while it is in use, including
short commands. A confirmed expiry fails the operation without replay. Later
work opens a fresh sandbox in the same selected Runner; old files do not
carry over.
Automations support explicit overrides for Local and SSH Machines only.

Set `runnerId` before the first message with
`PUT /api/bots/{botId}/sessions/{sessionId}/runner`. A started Session returns
409. An empty value follows the Bot.
`POST /api/bots/{botId}/runner/reset` resets an idle Bot's E2B Sandbox.
`session_new` takes `runnerId`. If omitted, a child of the same Bot uses the
parent's Runner. A child of another Bot uses that Bot's Runner. `runner_list`
returns Local and the registered Runners in `runners`, with ID, name, kind, and status, with
the bot's default first. The stored kind `runner` identifies an Outbound
Machine that connects through `dex-agent`. An offline Machine remains listed. The tool includes
`desc` when the owner sets a description on the saved Runner in Settings.
This plain text is data. It does not change selection or access and does not go
into the system prompt. The tool does not show configuration or secrets.

A fork keeps its source Runner unless it selects Local or a registered Runner.
Use `runnerId` in `POST /api/bots/{botId}/sessions/{sessionId}/fork` or `session_fork`.
When the Runner changes, the fork has no cwd. If copied history ends on a different Runner, the engine appends one
`dex.runner` entry. The model reads its notice before the next input. The
transcript projects a `boundary` item with `boundary: "runner"`. The entry
records the Runner the history left. A fork before that entry uses the
recorded Runner as the source of its own boundary check. Files, commands,
and queued input stay on the source Runner. A fork with no copied history
gets no notice. A retry with the same ID must request the same Runner. It returns the saved
fork even if that Runner is unavailable.

A change of the Bot's Runner keeps a person's queued text messages without
attachments when native execution has no record of them. Each message keeps
its Session, request ID, receipt, source key, and order. After the change,
dex retries admission on the new Runner. It does not copy files or change
explicit Runner selections. Following Sessions and Automations clear their
cwd and use the new workspace. The backend releases the earlier Runner as
before. A Session that pinned the earlier default E2B Runner uses a separate
sandbox after the change.

A per-Bot fence orders the change with native admission and operations that
can start work with the current setting. The change fails fast with 409 if
one of those operations holds the fence. It reads the open Harness locally,
without opening a Runner or holding the control writer. If a following
Session has a native conversation but the Harness is not open, dex cannot
verify the state and refuses the change. The write transaction verifies the
same pending receipts and checks for other work again before it commits.

Input that native execution accepted, an unsettled Stop, a starting or running
Process, and a Process with an unknown outcome still block the change. A
missing control admission marker does not prove that native execution did
not accept the input. Messages with attachments and internal inputs must
settle before the move.
