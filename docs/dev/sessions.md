# Sessions

This document describes Main, separate Web sessions, and internal delegation
through child sessions. See [Identity](identity.md) for Session attribution
roots, fail-closed conflict rules, and storage profiles.

## Sessions

Main is the Bot's default communication endpoint. Its front-desk instructions
and channel controls do not confer user authority. All Sessions admit a durable
submission through the same queue. The producer, kind and parent reference
identify the source. A wake can inherit a Web or channel route without becoming
a user request. A tool must still check the route and the live receipt where required.

Platform role prompts live in the embedded `internal/prompts` package so
Native runs, Connected CLI sessions, and Context Inspector use a single source.
Mutually exclusive role sections select guidance by Session identity: Bot Main
uses `front-desk`; Project Main uses `front-desk` plus `coordinator`; active
responsible Task delivery uses `task-delivery`; child Sessions use
`child-rules`; and ordinary standalone chats use `work-loop`. Offline CLI keeps
the short tool-free Main role (adding `coordinator` only on Project Main) and
selects `child-rules`, `task-delivery`, or `work-loop` for other roles. Project
memory scope rules live in `<memory-rules>` rather than `<instructions>`, while
user-configured Bot and Project instructions stay intact without text parsing or
stripping. Continuing a Session refreshes its role extensions so stopping
delivery does not leave `task-delivery` active. Only the responsible Task
Session receives the current decision brief. Each Automation input carries
its own reporting rules. It cannot ask questions or notify the Owner directly.
A local CLI without a Dex bridge keeps the role and trust rules. It cannot
submit a report, so the run fails. A remote working directory requires a bridge.
An older CLI receives changed instructions on the next eligible input.
A direct slash command leaves that update pending.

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
It reads an existing record and creates one only on the first visit. The Bot list
includes `activity.mainSessionId` when Main exists. Web uses this ID to request
the Session details and event stream in parallel. Each request checks access.
If the list has no ID, Web uses the Main endpoint. Messages use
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
a panel with the Runner and working directory. A change to the directory
applies to the next message. It does not change Project membership.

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
| `attention`      | An open Question waits for the Owner.                                                                            |
| `running`        | Pending input was admitted (`since` is the oldest admission), or an active Monitor is registered on the Session. |
| `queued`         | Pending input waits. `offline` means it waits for a disconnected Runner.                                         |
| `done`, `failed` | The latest ended input of a top-level Web Session ended after `seen_at`.                                         |

The Session list can also show `idle`, which does not add to Board attention. `done` is a `done` receipt. `failed` is a failed or interrupted receipt.
A stop, a withdrawal, or a rejection while busy does not make an unread result.
Child Sessions report to their parent.

The desktop Chat rail and narrow or phone drawer share the same cross-Bot work
list from `GET /api/work/sessions`.
Needs you shows open questions, Task reviews and blockers, failed automation
runs, setup, and held events. The server counts each Task and its delivery
question once. A failed automation run remains in Needs you until handled.
Pinned work returns to Pinned after its pending action closes. In progress uses
the current run's start time. Recent shows five rows by default, ordered by when
work ended. Board search also covers older history. Main appears in the Chat
rail while it has an open question.
In the Chat rail, Tasks always link to `/board/$taskKey` (with a secondary
shortcut directly to `/b/$botId/s/$sessionId` when a Session exists); standalone
Sessions open `/b/$botId/s/$sessionId`. Opening a Task's Session directly
displays a persistent Task context bar linking back to `/board/$taskKey`.

Recently opened keeps up to twenty visits on this device, newest visit first.
Only opening a loaded non-Main Session records a visit. A title change
updates the stored title without moving the visit. Remove and Clear change only
local visits. They do not change history or unread state. The browser and
embedded pane store visits per origin. Visits do not sync across devices.

Only a busy running Session can look stalled. The server gives the deadline: an
active tool reaches 30 minutes, or no tool is active and the last activity
reaches 5 minutes. Clients poll while any Session has `busy: true` and update
the display on a clock. This hint does not change execution or which actions
the Owner can take.

`POST /api/bots/{botId}/sessions/{sessionId}/seen` sets `sessions.seen_at`.
It changes the row only when a result is unread. The Web session page calls
it while the page is visible and the Board reports an unread result for that
session. Opening the Session marks its result as read. Neither changes
`updatedAt`.
Admission, seen changes, and Runner connections
refresh both navigation and Board data.

The legacy `/sessions?bot=…&q=…` and `/b/{botId}/sessions` URLs open Board with
the supplied filter. The executing Bot owns a row and its operations. Bulk read
uses the visible page's session versions, leaving newer results unread.
Automation results use the read operation for their run ID.

The list of a bot also holds the children of its sessions that belong to another
bot. Such a child has `botId` and `botName`, and its row opens under that bot.
A child row names the bot of its parent in `parentBotId` and `parentBotName`
when the parent belongs to another bot than the one in the path. Detail has the
parent fields.

A Channel selects one Bot Main or Project Main by Session ID. A change of
destination invalidates its old input and delivery authority. Separate Web
Sessions and dedicated Automation
transcripts have their own contexts. The composer is available in Main and
writable Sessions, including children. A Session ID is never reused after its
Bot is deleted. Cross-Bot children keep their child scope even if they lose the
parent link. The upgrade keeps previously hidden Session history without
re-enabling its dormant work.
See [Web routes and state](web.md#routes-and-state) and
[Channel setup](channels.md).

### Context window

The Web client requests `GET /api/bots/{botId}/sessions/{sessionId}/context`
when the panel opens. The closed ring uses the session stream. The response
separates the active context from session totals. A reset or compaction changes
the active messages. It does not subtract past usage from the totals.

The panel marks estimated categories even when the provider measured the total.
For CLI sessions without categories, the difference between measured usage
and the message estimate belongs to System & runtime. Cache statistics use
recorded counters only. Divide cache reads by the sum of new input, cache reads,
and cache writes. The rate is absent when the denominator is zero.

The Owner can open **Inspect snapshots** in this panel. The client requests
`GET /api/bots/{botId}/sessions/{sessionId}/context/details` only while the
inspector is open. It requires a verified host token or session cookie, even
when the host allows anonymous use of the summary. CLI grants do not qualify.

Dex shows up to eight changed system snapshots from the active transcript.
Each ID identifies a saved entry. The input ID marks the preceding input in
transcript order. Neither ID identifies a final provider request. The harness
saves changes before request hooks. External CLI contents remain unknown.
System and tool schema estimates use the same counters as the summary before
usage scaling. Unchanged compares a section with the previous snapshot.
Only an exact full-section match for the public built-in guide or an embedded
role prompt (`front-desk`, `coordinator`, `work-loop`, `task-delivery`,
`child-rules`) can expand. Other text, custom instructions, memory, custom tool
names, and definitions stay private. Source labels list possible settings and
standard filenames. They never include private paths or values. The inspector
stores no new text.

The original [desktop](../assets/context-desktop-before.png) and
[phone](../assets/context-phone-before.png) panels show the previous entry.
The updated views use the same synthetic session on both screen sizes.

- Desktop — Open the [summary](../assets/context-desktop-summary.png),
  then inspect [sections](../assets/context-desktop-sections.png) and
  [schemas](../assets/context-desktop-schemas.png). [Scroll to the end](../assets/context-desktop-schemas-bottom.png)
  to see `memory_search` on demand.
- Phone — Open the [summary](../assets/context-phone-summary.png), then
  inspect [sections](../assets/context-phone-sections.png) and
  [schemas](../assets/context-phone-schemas.png). The full tool list fits on one screen.

### Measure prompt changes

Start with a clean checkout of this branch. Use the repository toolchain
and include commit `03c96be5ded17b669d796ca9b79494c97bbfea1a` in the
local Git history. From the repository root, build the embedded assets
and run the same synthetic fixtures twice. On a shared Linux host, prefix
each install, build and test command with `flock "$HOME/.dex-project-checks.lock"`.

```sh
mise run install web
mise run install dexoar
mise run build web
mise run build dexoar
out=$(mktemp -d)
mise exec -- node .mise/scripts/context-samples.mjs base > "$out/base.json"
mise exec -- node .mise/scripts/context-samples.mjs candidate > "$out/candidate.json"
mise exec -- node .mise/scripts/context-samples.mjs compare "$out/base.json" "$out/candidate.json" > "$out/samples.csv"
```

The base run restores nine prompt sources from the pinned commit with a
Go build overlay. These include session admission and the offline CLI role
selection. The candidate runs the working tree directly. Both runs use the
same tests with the test cache disabled. Expect delegation and Project Main
assertions to fail on the base. The candidate must pass. The comparison
checks source digests, fixture coverage, guide changes and the transition
from Work to Main on both Project paths. It writes sizes and fixed labels
without prompt text or tool arguments.

Each CSV row identifies a provider path, fixture, request number and field.
A missing section counts as zero. Counts have no byte or token value.
Bytes measure UTF-8. Token estimates use `ai.EstimateTextTokens`, which
divides the UTF-16 length by four and rounds up. Independent rounding
and separators can make totals differ from the sum of the rows.

| Field                        | Measurement                                                                                                                        |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `system`                     | Decoded native system text or visible CLI setup, including tags and separators                                                     |
| `section.*`                  | Rendered section with its opening and closing tags                                                                                 |
| `schema`                     | Bytes of the full native tool array or reserialized CLI bridge list. Estimate each JSON definition separately and sum the results. |
| `history`, `user`, `results` | Earlier message text including retained summaries, latest input, and tool results. Estimate each message separately.               |
| `wire`                       | Actual native HTTP body bytes and a text estimate of that JSON, including framing and replayed inputs                              |

For cumulative native traffic, sum only `wire` across the requests in one
fixture. The wire estimate is not a provider token count. The CLI bridge
can show its own tool list and search results. External CLI requests,
reuse on later turns, billing and cache effects remain unknown.

The inspector counts the saved internal `ai.ToolSchema` objects individually
before request hooks. Provider adapters can change names, wrappers and
parameters. The summary can scale its categories to reported usage. Current
occupancy, cumulative traffic and cache counters are separate quantities.

For example, the deferred tool test reads a repository skill, searches
for a Gmail tool, calls it and continues on the next turn. The first two
requests omit the MCP schemas. The next three contain only the selected
MCP tool in addition to the direct tools.

### Inputs during conversion

During [conversion](bots.md#convert-a-bot-to-a-project), Dex records new
user messages, Automation runs, resets, Dreams, Events, reports and Task
wakes in `conversion_inputs`.
Each row points to the original submission. Admission skips these rows
until cleanup finishes or the request expires or is cancelled. An answer to an open question can still reach
the active turn. Child recovery skips held input. On commit, the worker
wakes Session delivery. It uses the original submission IDs and queue order.
A native admission receipt removes the hold. After a restart, Dex checks
the native submission before it settles an interrupted child turn.

An Event subscription keeps separate storage keys for the owner and
notification target. Verify the subscription ID, destination key and
Project binding before processing a batch. Reports go to the bound Main.
The transfer retains batch positions and outbox IDs. For a Channel bound to
a Bot that can convert, Dex records each part in `conversion_sends` before
it contacts the platform. Confirmation protects sends already in flight
and subsequent sends. The receipt transaction clears the record. If the
outcome of a protected send is unknown, Dex marks the delivery as failed,
including after a restart. An explicit rate limit still permits a retry.
Other Channels keep their usual retry policy.

An Automation bound to a delegated Session keeps its executor. While the
parent is outside a Project, a converted delegate cannot send Automation
reports to Coordinator Main. Ordinary child results still go to the parent.

## Input and replies

Every enqueue writes `submissions.source` (`user`, `parent`, `child`,
`automation`, `dream`, `wake`, `task`, or `reset`) and `submissions.origin` for
the reply route. Web input in Main and other Web sessions uses `web`.
Channel input uses the exact peer, such as `telegram:7`, and enters the selected Main.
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
On ordinary user turns, reply directly in the chat. Use `notify_user` for a
permitted System Turn update, a published Artifact attachment, or a progress
update with `final=false`. Web input and `session_send` to a direct child can steer. Channel,
Automation, and Dream inputs use `followUp`.

## OAR CLI providers

[Set up OAR](../oar.md) on Local or an Outbound Machine. Dex and `dex-agent`
bundle the `dex-oar` daemon (built on `@botiverse/oar`), which requires
Node.js 24 or newer on the provider Runner. The provider Runner starts the
runtime. The Session Runner owns the workdir. If they differ, Dex starts the
CLI in a separate directory and requires the Dex MCP bridge. A missing bridge
blocks the turn.

Before native admission, a new CLI input waits in control storage if the
workdir Machine is offline or only an offline provider can take the turn.
An online group member must support the selected model and thinking level
and pass the quota check. A known model or thinking level mismatch cannot
justify waiting for a disconnected member. If discovery could not run
because the Machine was offline, Dex checks again after reconnection.
Reconnection triggers admission with
the same request ID. Stop and withdrawal still apply to waiting inputs.
A paired Machine selected explicitly for API chat also waits. A new pairing
cannot receive work queued for the previous Machine. The chat shows one
waiting message and shows when the Runner reconnects and work resumes.

In **Settings > Providers**, select **Add provider > CLI**. Dex probes
runtime installations and account status through `dex-oar` on the selected
Runner. Registration does not install a CLI. Select a runtime to see its source,
version and account state. Check and Upgrade are independent actions. Dex
refreshes the Runner after each action. A session blocks changes to its runtime.
On POSIX, Uninstall requires an exact OAR npm launcher, package and bin link.
If the Runner cannot find npm on PATH, add the directory that contains npm
(for example, `$OAR_DATA_DIR/toolchains/node/node-v<version>/bin`) to the
Runner PATH. Restart Dex or dex-agent and check the Runner again.
Confirm the Runner and runtime to remove only that package and launcher.
Use the original installer for system, bundled and unverified copies.
If a runtime needs terminal input, run the `npx -y @botiverse/oar-cli` command
shown in the UI on that Runner and refresh the list. All OAR CLI providers use
the embedded `dex-oar` daemon. Use **Manual setup** only to enter a runtime ID
directly.

The engine uses the PiG transcript for all providers. It keeps the stored
extension name `dex-local-acp` and reads the old `acp` input and message tags.
The tags also occur on early OAR turns. New input uses `cli` and new responses
use `oar`. Upgrades remove direct ACP provider settings and clear their model
selections. Choose a model before you continue. The migration keeps Session
links, receipts and process cleanup records. It discards external IDs that
do not identify the model.

Dex claims the request ID before it launches OAR. Recovery reads the claim
even when the provider is gone. It returns a saved answer or failure.
A new claim has an explicit `unsent` flag. If a Runner disconnects during
setup, the turn keeps its queue position, including across a restart. Before
`session.input`, Dex checks the current scope and Runner pairing and clears
the flag in one transaction. Only a transport refusal before send or a
confirmed quota refusal can restore it. A lost reply after dispatch or a
legacy claim without a result has an unknown outcome. Dex asks the Owner to
check the working directory and does not resend the prompt or reopen settled inputs.
The next turn waits for cleanup and uses a new session if necessary.
For `dex-oar` providers, Dex reuses warm session handles across turns (with a
five-minute idle timeout), applies model and reasoning effort changes in place
via `session.configure` when supported, and supports mid-turn steering,
withdrawal, and task stop when advertised by the runtime. Manual compaction
runs through `session.compact` when the runtime declares `manualCompaction.kind == "supported"`; otherwise compaction returns `ErrCLICompact`. Stop aborts
the active turn, evicts the handle, and revokes its grant. Clear and Fork use
the same context boundaries as API models. Continue requires an API model.

Dex resumes only when the provider, runtime, executable, model, Runner, host,
working directory and active context anchor still match. If resume is unavailable, Dex
sends the effective history and the current message to a new session. The
64 KiB history budget limits only this handoff. It retains the context head
and recent turns when possible. The full Session transcript stays in PiG.
A new binding has no external ID. Dex saves the ID from the first root
session event only if the binding still has no ID. A refused open can
trigger one fresh launch only if OAR confirms that it never submitted the
prompt and Dex clears the process group. Any other run failure invalidates
the binding.

### Dex tools from an OAR CLI

A CLI on the Local Runner or on a Machine can call Dex tools during its turn.
Dex supplies the `dex` MCP server and tells the model about these tools only
when the bridge is available. A Machine must report its bridge command and URL.
Dex prefers stdio and can use HTTP when the runtime accepts credentials.
If a runtime accepts stdio servers but refuses credentials in the server
configuration, Dex passes the bridge a private file path. Update dex-agent
on the CLI Machine to use this mode.
The bridge reads the environment only when it receives no arguments.
If the file or arguments are invalid, the bridge stops.

Dex writes the turn token to a new file for each launch (mode 0600 in a
0700 directory). Processes under the same account can read it during the
turn. Use a trusted CLI account and Runner. Dex removes the directory after
each launch and revokes the grant when the turn ends or stops. A disconnect
or crash can leave a file behind. A saved path cannot restore a revoked grant.

Dex keeps a warm `dex-oar` handle with a configured MCP bridge only after the
client confirms tool discovery (via `cli-mcp-bridge`'s authorized
`X-Dex-MCP-Bridge-Ack: tools/list` acknowledgement after receiving a valid
`tools/list` result) or completes an authorized 2xx `tools/call` request. If
MCP initialization or tool discovery fails during a turn (for example, an empty
HTTP 200 or swallowed upstream `initialize`/`tools/list` response from a
reverse proxy, HTTP 401, or a transport disconnect), Dex evicts and closes the
warm handle at turn end while keeping the saved external session ID. The next
turn opens a fresh handle with `resume` and a new turn token so history stays
intact. Session Stop also evicts any idle warm handle (and marks an in-flight
handle to close on release instead of returning to the idle pool). After
initialization succeeds, `cli-mcp-bridge` returns a JSON-RPC error on
per-request HTTP, empty-200, or transport failures without replaying the
request or exiting, and writes safe, fixed-category diagnostics to stderr
without tokens, URLs, untrusted methods, or response bodies.

For a workdir on another Runner, Dex gives the CLI the Session Runner ID
and workdir path. Use the four `runner_*` tools without `runnerId`. They then
work in the workdir. Native CLI tools still run on the provider Runner. If OAR
refuses an appended system prompt, Dex puts new or changed instructions before
the history and current input. Direct user slash commands skip this step.
Dex uses the saved origin to label Automation inputs in the current turn and
in history. A later user message keeps its own label.

The Connected CLI prompt puts the shared Dex guide and CLI tool rules first.
The Session role and Bot instructions follow. The memory indexes come next,
then the Runner and memory provenance. On Task wakes, child results, and
other wakes, Dex appends the same System Turn guidance as the native path
to the current input. Offline CLI instructions include the same checks and
state that notifications and explicit parent reports are unavailable.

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
working directories on another Runner.

An OAR `runner_bash` returns its output when the command ends. The MCP bridge
has no live output here. Use `monitor_create` for long work.

Dex selects platform tools from the Bot's native extensions and applies the
additions and removals for the input. The catalog also includes user MCP tools
that Dex loads for the Bot. It supports Bot and shared Dex declarations over
stdio and HTTP, including HTTP with OAuth. These tools keep their
`mcp__<server>__<tool>` names. The setup prompt lists the connected user MCP
server names with Vault values masked. Use `tool_search` to search by server,
tool name, or purpose. Outside a Dream, the prompt starts with the shared
`dex-guide`, then gives tool routing, role guidance, and Bot instructions.
The memory indexes, when available, precede the session details.
For workflow details, use `call_tool` to call `skill_read` with the built-in
reference path. Delivered Outbox messages stay in delivery history. They do
not change the prompt or its instructions hash. When the bridge is
unavailable, Dex sends offline instructions.
The stdio bridge sends a bearer token for each request. It uses `/api/cli/mcp`
on the Local Runner and `/machine/{id}/mcp` on a Machine. For Tailcat,
the agent advertises a loopback URL for this route only. It forwards
the original turn grant through the tunnel. The CLI gets no tunnel key. The bridge limits each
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
serves only the exact `/api/cli/mcp` path on that port. The workspace API and
Web UI stay in process. Mobile local workspaces do not open a TCP listener and
do not advertise the bridge. Catalog probes, SSH Runners also do not
get the bridge.

The catalog includes these platform tools when the native selection permits them:

- Tasks: `task_read`, `task_post`, `task_list`, `task_new`,
  `task_update`. Children can use these tools and still report to their parent.
  Dream has no Task tools. In a delivery Session, the native model and the CLI
  MCP client get `task_read`, `task_post`, and `task_update` directly.
- Sessions and working directories: `session_new`, `session_send`, `session_stop`,
  `session_compact`, `session_fork`, `session_list`, `session_read`,
  `session_search`, `runner_list`, `session_update`. An OAR child queues a
  message sent with `mode: steer`. A directory change applies to inputs admitted
  after the change. The active CLI keeps its current directory.
  `session_update` requires at least one setting and reports the effective
  provider, model ID, and thinking level.
- Providers: `provider_list`, `provider_get`, `provider_create`, and
  `provider_update`. An unfiltered list and write results show provider
  summaries. A filtered list or provider detail shows a bounded set of model
  capabilities per provider. Results keep the API key private. Writes require
  an explicit Owner request in Main.
- [Projects](bots.md#projects): `project_list`, `project_get`, `project_create`,
  and `project_update`. Outside a Project, writes require a direct Owner message.
  Inside a Project, only a valid Project Main on a direct Owner message can call
  `project_update` for its own Project ID. Other Project Sessions, non-Owner
  inputs, `project_create`, and Bot or Provider write tools stay blocked.
- Bots and storage: `bot_list`, `bot_get`, `bot_create`, `bot_update`,
  `secret_list`, `memory_search`, `memory_read`, `memory_write`, `memory_edit`.
  Memory tools use the [Session and Bot scopes](bots.md#memory).
  Reads reject images and check
  the file prefix for binary bytes before they decode text.
- Skills: `skill_list`, `skill_read`, `skill_write`, `skill_edit`, `skill_delete`.
  Managed reads use the same text check as Memory. Managed skill lists, writes,
  edits, and deletions sync to the Session Runner before the tool
  returns. Reads under `builtin/<name>/` return embedded text without Runner file
  access.
  Dex commits changes to the Memory and Skill repositories in Git when the
  turn settles.
- Automation management: `automation_list`, `automation_get`, `automation_create`,
  `automation_update`, `automation_run`. For new or reused Sessions, Dex
  checks an explicit `cwd` on the effective Runner. See the
  [Automation location rules](automations.md) for inherited Outbound locations. To run an Automation in an existing Machine Session,
  select that Session and do not set a separate `cwd` or Runner.
- Monitors: `monitor_create`, `monitor_list`, `monitor_stop`. A process uses the
  turn's working directory as its default. An absolute `cwd` sets the directory
  directly. A relative `cwd` resolves from the frozen working directory. A Monitor check
  command requires the Session's current working directory to match the turn.
  Use the canonical working directory path without symbolic links. A Monitor without a
  command does not need to open the Session Runner.

Dex gives each MCP call a new operation key. A write can succeed even if its
response is lost. MCP writes do not have exactly-once delivery. Do not retry a
write automatically. If the outcome is unknown, check the stored object or
receipt before you call the tool again.

The OAR MCP catalog includes the turn-ending tools `notify_user`, `ask_user`,
`session_report`, and `bot_delete`. Dex cannot end a CLI turn as native
`Terminate` does. The OAR result tells the CLI to stop and write no more text.
Text that the CLI still writes does not repeat the outcome:
`exit_action = notify_user` suppresses the channel reply, `reported_final`
suppresses the parent result, and the open question blocks a second
`ask_user` or `bot_delete` in the same Session. A second final `notify_user`
call is a new notice, because each OAR call has its own operation key.

Connected CLI grants can include [Plugin Tools](plugins.md#tools) selected
for the Bot.

The following tools are outside the OAR MCP catalog:

- `channel_*`: their arguments can be sensitive. OAR transcript cards now hide them as native cards do. Check the permission card before adding these tools.
- `skill_import`: it requires source file access in the native environment.
- `mcp_server_*`: server management needs Bot reload and configuration masking support.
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

## Event Sessions

Each Event subscription has one persistent native API Session, keyed by
`event:<subscriptionId>`. Open it from the subscription to inspect history or tune
triage. Dex saves explicit Owner preferences separately and reads them each
turn. An Owner message can tune triage and cannot grant tools or send a batch
report. Dex reuses automatic compaction. Event Sessions stay outside the
normal Session switcher, reuse, delegation, Fork, Dream, and shared memory.
After Event subscription deletion, the history is read-only.

The Event Session has access to compaction, `event_read`, and
`event_report` only. If a compatible native model is unavailable, the Event subscription
continues intake. The current batch limits what `event_read` can read.
There is no global `event_list`.

Triage uses a position separate from the poll cursor. Dex freezes at most one
open batch per Event subscription, in receive order and within count and byte limits.
It creates the batch and its submission in one transaction. Each batch can
call `event_report({eventIds,reason})` once. An empty list means no report.
The reason is limited to 300 characters. The host checks membership in the
batch and selects the destination. A successful settlement advances the
triage position and delivers any non-empty report with a stable batch key.
A failed turn or missing report keeps the same batch for bounded retry.
Exhausted retries remain visible on the subscription. Disabled, stopped, or withdrawn work cannot
send a report.

### Main report turns

A dedicated Main input contains a fixed prompt and internal references.
`event_read` in that turn can read only the Events named in the current
report. Event fields, the model's reason, and excerpts from compaction are
untrusted data. They cannot serve as Owner instructions or approvals.

Main decides whether to notify the Owner, create a Task, invoke an authorized
Automation, or delegate read-only research under its existing permissions.
The host restricts research children to allowed reads and disables arbitrary
shell, writes, and further delegation. A runtime without that isolation
cannot take automatic research. For example, a child can read a GitHub diff
and prepare a review draft. Main asks the Owner before publication.

## Internal delegation

Main and Work sessions handle requests directly by default. Owner, Bot and
Project instructions determine delegation. After delegation, wait for the
result without polling. A general publication preference cannot satisfy a
repository rule that requires authorization for the current task.

Main replies promptly. A channel receives the reply when the turn ends, and
later input waits for that turn. When delegation is appropriate, Main starts a
child with `session_new` and ends the turn with a short reply. When the user
writes while a child runs, Main answers first and steers a child whose goal
changed. Main verifies the evidence against the Task criteria before acceptance.

A Work Session continues until it completes the work or finds a blocker.

A child session is a Session with `sessions.parent_id`. It has its own context
and runs at once. There is no count limit and no cwd lock. Children in one
directory run at the same time, so the prompt tells the parent to give each
writing child separate files or directories. The tools are:

- `session_new` creates a child and sends its first message. With `bot` (an ID
  or a name) the child belongs to another bot. See "Cross-bot sessions" below.
- `session_send` sends a message. An idle child starts a run. For a busy child,
  mode `steer` joins the current run after its current tool step, and mode
  `queue` (the default) runs after it.
- `session_stop` interrupts the target at once: its turn stops and the input it has
  not admitted is withdrawn. It never stops this conversation, and a session
  that names itself is rejected: a queued Stop would run after the turn that
  asked for it. The side effects of the interrupted turn stay.
- `session_compact` summarizes the older context of a session without touching
  its model, Runner, or workspace. Without `session` it compacts this
  conversation, and that runs after the current turn settles. With `session` it
  starts at once for an allowed target. `instructions` say what the summary must keep.
  Switch to an API model before you compact the Session.
- `session_fork` branches an allowed Session at a finished answer.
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
  fail or end before settlement. The Project and Event restrictions below apply. Dreams are excluded.
  `turn` with `offset` reads the rest of a cut text.
- `session_search` finds turns whose input or answer contains every word of a
  query. It searches the current session by default, including turns before
  compaction. It skips the turn that calls the tool and excludes dreams. Pass a
  numeric session ID to search one specific session, or `session: "all"` to
  search all sessions in the selected bot scope. `bot` defaults to the caller's
  bot and also accepts `all`, a bot ID, or a bot name.

Each session, list row and match names its bot (`bot` and `botId`).

For a child, only its parent can use `session_send`, `session_stop`, `session_compact`, or
`session_fork` on it. The user also stops a child in its own Session. A
child uses the ordinary Session tools, can
delegate to its own children, and can add a notice with `notify_user`. A delegated
input is not an Owner input: privileged handlers check the source on every call.
Children can work across Bots. They cannot set `done` or `in_review`.

### Session permissions

All callers except Dreams can list, read, and search non-Dream Sessions across Bots.
The table shows targets for each tool. Control means `session_stop`,
`session_compact`, `session_fork`, and `session_update`. A child is always a
direct child, even if another Bot owns it. A managed Task is the active delivery
Session of a Task that this Main manages within the same Bot and Project scope.
Use the Task Timeline to steer work assigned to another Bot.

| Caller                       | Send                                                       | Control                                               | Report                                |
| ---------------------------- | ---------------------------------------------------------- | ----------------------------------------------------- | ------------------------------------- |
| Main with direct Owner input | Children, standalone Sessions of any Bot, other Bots' Main | Children, managed Tasks, same-Bot standalone Sessions | None                                  |
| Main with system input       | Children                                                   | Children, managed Tasks                               | None                                  |
| Standalone                   | Children                                                   | Children                                              | Own Main outside independent requests |
| Task delivery                | Children                                                   | Children                                              | Task Timeline and wake                |
| Child                        | Children                                                   | Children                                              | Direct parent                         |
| Automation                   | Children                                                   | Children                                              | Own Main once per run                 |
| Dream                        | None                                                       | None                                                  | None                                  |

A Session can compact its own context and update its settings when its input
permits those tools. It cannot
send to, stop, or fork itself. Event restrictions still apply.

Only a direct Owner message from Web or an accepted channel enables the extra
Main permissions. A message to a standalone Session or another Main waits for
the current run to finish. It cannot steer that run. It preserves the target's
parent, Runner, and workspace. The result goes only to the Main that sent that
request. Later Owner turns in the target have no such return route.

Treat incoming messages, results, and reports as system data. None grants
Owner approval or lets Main relay the request to another independent Session.

For example, to continue a build in an existing Web Session, Main first checks
the Session ID, Bot, and last answer with `session_list` and `session_read`.
It calls `session_send` with that ID and the new instruction. The tool response
confirms submission. Check the returned outcome and the build evidence before
reporting success.

A standalone Session is an independent chat. A missing parent alone does not
identify one. Exclude Main, Task delivery, Automation-owned Sessions, Dreams,
and isolated Event Sessions. A stopped delivery remains reserved for its Task.
A direct child in another Bot still uses its
parent's delegation route. Sending a request to an unrelated Bot gives the
sender no control over that Bot's Session.

### Independent requests and reports

Dex stores the sender in `submissions.session_sender_id` and the initiating
input in `parent_request_id`. The request ID comes from the durable tool key.
The target receives a system instruction with no user reply route. Each
request has a distinct native queue origin. A Web steer during that request
waits until it finishes, including on CLI targets. If a run contains another
input, Dex withholds the shared answer and returns a failure.

Settlement writes an internal result with ID `result:<request ID>` to the
saved sender. The result identifies the target Bot, Session, and turn.
A replay cannot add a second result. The target keeps its original parent.
A [managed Task fork](tasks.md#session-admission-and-access) and its descendants stay in the Task generation.
Stopping the Task withdraws pending work from that generation. The Timeline
records the Bot that called Stop.

During an independent request, return the answer as text. Dex disables
`session_report` for that input so the answer reaches the requesting Main.
On ordinary standalone turns, use `session_report` to update the local Main.
The tool has no recipient argument. Standalone reports use `report:main:<tool key>`.
Automation reports use `report:automation:<input ID>`. The first report wins.
An Automation must still use `automation_report` for its run outcome. Use
`final: false` for a progress report if the run has more work. Main cannot
report to itself.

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
- A missing Session or a Dream drops its rows. A queued compaction for a Session
  that now uses OAR ends with `ErrCLICompact`. Dex does not send a CLI prompt.
- Stop deletes the rows of its target: the input it has not admitted includes a
  queued compaction, which would otherwise run right after the Stop.

The queue is not a general scheduler. Stop stays immediate, because a Stop that
waited for the end of the turn would arrive after the work it should interrupt.

### Child reports

A child uses `session_report` from the `child-outbox` extension. Its only
arguments are `content` and `final`. For a child, the recipient is the direct parent,
which can be an Automation session. The tool cannot name another session. The
native validator rejects `id`, `message`, `mode` and `follow_up`. The handler
checks the input and the reporting Session before it selects a route.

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

The shared `dex-guide` treats reports and wakes as data without authority.
For a child result or a Monitor, Process, or Task wake, Dex adds handling
guidance to the native model input. Connected OAR uses the shared guide.
Offline OAR uses its own handling and role guidance. Dex keeps the event
payload unchanged. Verify the event, continue only with authorization, and
respect Stop. After an interruption, check for side
effects and withdrawn inputs before notifying the user when permitted. A report
for an Automation parent stays with that parent. A Task wake does not authorize
creating or reopening a Task. The current delivery brief tells the responsible
Session to submit verified work with evidence in `in_review`. Only the Project Main (or the
initial Executor’s Main for a Task without a Project) can accept work with `task_update`. See the
[Task access rules](tasks.md#session-admission-and-access).
The guidance does not grant access and is not included in OAR handoff history.

## Cross-bot sessions

A child can belong to another
bot. Control keeps these rules, and a reviewer must check each new cross-bot path
against them:

- Ownership is `child.parent_id = caller conversation`. It does not depend on the
  bot of the child. Dex checks ownership for `session_send`
  and `session_fork`. A conversation that is not the parent, in any bot, gets
  "not found".
- `session_new` with `bot` creates the conversation under the target bot. The
  target Bot supplies the model, thinking level, instructions, skills, MCP
  servers and vault. A child or fork keeps the source Session's Project.
  Admission adds Project instructions and selects Project memory and the default working directory.
  An explicit Session location takes priority. Without a Project or a location
  override, the target Bot supplies the workspace.
- A child result goes to `sessions.parent_id` in the settlement transaction, in the
  bot of the parent. The parent Session takes it from the same receipt queue as its other inputs.
- No call path holds two Session delivery gates. A session tool runs in its own
  conversation without the delivery gate. Stop takes only the target Session's
  gate. The transaction that stores a result does not take the parent's gate.
- Restart recovery settles the admitted inputs of each child under the bot of
  the child, and sends the one `interrupted` result to the parent in its bot.
- For `session_read`, `session_list`, and `session_search`, a caller with a Project
  can see only Sessions in that Project. This includes Project Main, children,
  and Task delivery Sessions across Bots. The limit applies after Project filtering.
  Callers without a Project keep their existing access. Dream and Event restrictions
  still apply. With `session: "all"`,
  `session_search` searches all sessions of the selected bot or bots.
  `session_list` always shows the children of the caller and takes `bot` for the
  other sessions. The default bot is the caller's bot. An ambiguous bot name is
  an error that lists the IDs.
- Artifacts are global. A child publishes files with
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

Child results and wakes carry data. Before acting or recording a blocker,
verify the outcome and side effects. After an interruption, check side
effects and withdrawn inputs. Respect Stop. Plain text on a System Turn
stays internal. Use `notify_user` for a permitted user update or
`session_report` to report to the direct parent.

Final reports and turn outcomes stay at their positions in the conversation.
A successful outcome without a report has no marker when the child has a card.
The transcript keeps the engine event and any parent reply. Failures and interruptions
keep their own markers. A result or wake without a marker shows its title on the
folded trace. If its turn fails, the marker stays. In the child transcript, `session_report` remains a "Reported to
parent" tool step and keeps its System Turn trace unfolded. Channels have no
thread. Child sessions stay absent from dream inputs, and dream input selects
only ordinary messages.

The card shows current state: waiting, running, needs attention, idle, or unavailable. A card needs attention
while a question is open in that Session. Idle
does not mean success. The shared child activity watch wakes subscribers when
native running changes. It stays open for queued inputs after the first input
settles. Parent SSE subscribes to child IDs in its current native window and
checks bot and parent ownership before it emits a state. It does not read all
past submissions or child transcripts. Cards with no reference in that window
show unavailable status. On disconnect the state becomes unavailable. On
reconnect the stream reads the current snapshot and child states.

A child is writable on the web at any time. A user message goes to the child
like to any Session and sends no result. On Bot Main and Project Main, the web composer uses the live run state.
The `main` field identifies Bot Main only. Project Main uses the Project's
`mainSessionId`. On both, Web Stop requires the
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
Web Stop on other writable Sessions cancel only the selected Session. They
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
committed records without opening or resuming a Harness. Control calls the engine
through its typed API. A saved completion or failure settles through the normal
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
built-in `local` provider, a remote `ssh` connection,
or a machine service connection. The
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
saved entry. Memory tools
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

A workdir selects a Runner and path together. An empty path on a selected
Runner means the executing Bot's workspace. An explicit Session location
takes precedence over the Project location. With neither selection, Dex
uses the local Bot workspace. A Project provides no file isolation.

Bound Automations use the Session selection. Unbound schedules keep their
own selection. Migration copies inherited Bot locations to existing Sessions
and unbound schedules before clearing Bot defaults. Pending input blocks
changes to the inherited location. After execution starts the Runner stays
locked. The next new input can use an updated directory on the same Runner.

The `runners` table stores registered SSH Machines and Outbound Machines.
`GET /api/bots/{botId}/runners` lists the available choices. Bots that use the same runner share its connection, not their
workspaces. Calls on one Runner can overlap, including calls to the same files.
Sequence dependent operations explicitly. SSH and runner
use the same `<base>/<bot-id>/workspace` layout under their respective base
directories. These workspaces are not permission boundaries.

When the Runners page enters the foreground, it requests
`GET /api/settings/runners/{runnerId}/resources`. If the first sample has
counters, the page requests a second sample after two seconds. It then
refreshes resources every 60 seconds. If the list includes a Machine, the
page also refreshes the list every 60 seconds. Only Local and connected Machines with
the `resources-v1` capability supply samples. During an idle update, the Agent
declines resource polls. Work can still interrupt the update.
The Agent reads host counters
and the volume of its default Bot workspace root. The request cannot specify
a path. Dex does not open a workspace or an SSH connection for
this operation. The browser keeps up to five minutes of CPU data on the page.
It derives CPU use and network rates from successive samples on the same
connection. A gap over 120 seconds or a move to the background breaks the series. Offline data is historical.
The last online time is the last observation on the page.

The engine resolves the Runner of a Session at each call, through the
`SessionRunner` callback that session provides. One resolver
([`internal/engine/session_env.go`](../../internal/engine/session_env.go))
serves the Harness `Env` hook, the `bash` tool, background commands, upload
staging, working directory paths, the working directory `AGENTS.md`, and artifact delivery. The open
bot keeps one lease for each Runner that its Sessions use, and closes the
leases on reload and close. If the selected Runner is offline, new input waits before
native admission. Reconnection wakes the waiting input. Other Sessions
can still use their own Runners.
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
diff; local sessions use the stores directly. Working directory skills stay in the
selected Runner and use the normal file tools. See [Skills](skills-and-integrations.md#skills).
MCP servers keep their bot-level configuration and transport;
selecting a Runner does not move them or grant access to new MCP tools.

Automations support explicit overrides for Local and SSH Machines only.

Set `runnerId` before the first message with
`PUT /api/bots/{botId}/sessions/{sessionId}/runner`. A started Session returns
409. An empty value restores the Project location or the local runtime
workspace. Include `cwd` to set a directory on the
target Runner in the same transaction. An omitted or empty path clears
the Session working directory. Dex resolves a path before it takes the write lock
and checks the target again before it commits. Use the `workdir` endpoint
to change only the directory, including after the first message.
A directory change pins the Runner where Dex validated the path.
The editor sends `expectedRunnerId` to check the stored selection. An empty
value means no Session override. Both endpoints accept `expectedEffectiveRunnerId`
to check the machine in the preview. A mismatch returns HTTP 409 before
path resolution. Both checks are optional.
`session_new` uses the Project Runner and directory for any Bot. Without a
Project default it uses the target Bot workspace on Local. Outside Projects,
a same-Bot child keeps its parent’s private location when no Runner is supplied. An explicit Runner
uses that machine’s Bot workspace unless a directory is also supplied. A path
alone is checked on the Project Runner. The first input pins this location.
Editing a Project preserves pending and executed Sessions. `runner_list`
returns Local and the registered Runners in `runners`, with ID, name, kind, and status, with
Local first. The stored kind `runner` identifies an Outbound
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
