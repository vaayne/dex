# Bots

This document describes bots and the HTTP API, settings, memory, and the bot
tools.

## Bots and HTTP API

One owner can create several bots. `GET /api/bots` returns
`{bots: [Bot]}` in creation order. Each list entry has `activity` with
`activeSessions`, `runningChannels`, and `enabledAutomations`. One SQL query
counts sessions and automations across all bots. A child session counts when it has pending input, like any other visible session. Each session
counts once. Channel counts come from the app registry. The web polls this
list every three seconds and shares its cache across bot pages. The same
response includes per-bot `automationFailed`.
These fields come from the activity SQL query. `POST /api/bots` accepts a name
and optional primary model, model thinking level, fallback model and instructions.
A new Bot copies omitted models from the built-in `default` Bot.
Dex skips unavailable models. An inherited model includes its thinking level.
An explicit model starts with its own default unless the caller specifies a level.
Instructions do not inherit. Empty strings clear a model.
`POST /api/bots` returns the created Bot with a UUID v7
ID (`201`). The ID is read-only. `GET` and `PUT` on `/api/bots/{botId}` read
and save one bot. Names and models use the same validation for creation and
updates. A fallback model needs a primary model. `botModels` wraps the runtime model catalog for each bot: if a
bot's primary model is missing or returns an error before any response block
streams (excluding aborts and context-overflow errors), `botModels` switches to
the bot's fallback model. If the primary uses the built-in catalog, a missing ID blocks this switch.

Bot resources require an explicit Bot ID, including `default`. An unknown
Bot or a resource owned by another Bot returns `404`. See the
[HTTP contract](../../api/openapi.yaml) for routes. Execution IDs can match
across Bots, so live streams use `engine.Ref{BotID, ID}`.

Only the Owner can permanently delete a Bot. Both built-in Bots and the Bot
asking the question cannot be deleted. A pending input, running process,
Monitor check, external Task run, stop receipt, or unsettled cross-Bot work can
block deletion. A Bot with native work but no control receipt also blocks
deletion. Stop work before asking again. Dex also lists assigned Tasks and
Automations that block deletion. Reassign the Tasks and remove the schedules
before you delete the Bot.

A Bot fence and a native reservation order deletion against execution and
private file writes. The SQLite writer checks that the Bot still exists before
it accepts input or saves configuration. A committed deletion removes the Bot
from all live views. Its Bot routes return `404`. Shared Artifact links are an
exception: they use the former Bot ID as a lookup key.

A pending `bot_deletions` receipt retains only the information necessary to
finish reclaiming resources. The app stops only the Channels still bound to the deleted Bot Main.
Transferred Channels keep their pairing and webhook addresses. The app
invalidates MCP OAuth attempts and closes native execution before
removing private files, memory, and attributable legacy Vault files. On any
failure, startup and a periodic job retry. The Bot never opens again while
cleanup is pending. Memory removal commits the current change and does not
rewrite shared Git history.

The archive removal migration rejects archived Bots and pending archive approvals.
Previously archived Sessions become visible without restarting their scheduled work.

Session, health, maintenance, models, provider settings, and
`/api/automations/preview` stay global. Separate services own global settings
and bot state. The settings lock orders provider saves and local engine
configuration. Each settings request releases that lock before it waits for
its own discovery operation. The bot lock orders bot writes,
credential ownership checks, channel changes, and setup sessions across all
bots. Bot model checks distinguish pending discovery from an invalid model.
The lock order is bot, then settings. Settings never takes the bot
lock. Each service writes separate rows. Creating or selecting a bot does
not configure providers.
One scheduler job checks automations across all bots and posts each prompt
with the saved bot ID. See [Skills and Integrations](skills-and-integrations.md) for the reload lifecycle.

`GET /api/settings` returns saved provider instances, directory entries, and API protocols.
**Settings → General** edits the `default` Bot with `PUT /api/bots/default`.
Each Bot keeps its home and runtime workspace. Set a working directory on
a Session, Project or unbound Automation.
See [Session Runners](sessions.md#session-runners) for the limits.
See [Channels](channels.md) for pairing and runtime status.

## Projects

Dex uses the `default` Bot without a Project. A Project groups work by ID.
Bots keep their own homes. Existing Sessions, Tasks and Automations have no
Project. The optional `projectId` in their responses identifies assigned work.

The Board, Automations and Artifacts pages share the same Project views.
For the list APIs, omit `projectId` for all work. Use `none` for work without
a Project or the Project ID for one Project. Combine this with `botId` to
filter by assignee, schedule owner or Version publisher.

Agents can use `project_list`, `project_get`, `project_create` and
`project_update`. Outside a Project, all four tools use the same access checks
as the Bot tools. Inside a Project, only a valid Project Main on a direct Owner
message can call `project_update`, and only when the target resolves uniquely to
its own Project ID. Other Project Sessions, non-Owner inputs, `project_create`,
and Bot or Provider write tools stay blocked. The tools call the Project service
without a control token. The list returns only IDs and names. For a read or
update, set `project` to an ID or a unique name. An exact ID takes priority.
If a name matches several Projects without regard to case, the tool returns
candidate IDs and names for reads or when the caller may update at least one
match, and rejects otherwise. Select an ID before you retry.

For `project_create`, supply a name and a canonical UUIDv7 `requestId`.
Reuse both the ID and the same fields on retry. For `project_update`, omit
fields to keep their values. To change `workdir`, supply both `runnerId` and
`path`. Set both to empty strings to clear the override.

Use `POST /api/projects` with a name. To retry safely, supply a UUIDv7
`requestId` on the first request and repeat the same fields. This ID becomes
the Project ID. A different payload with that ID returns 409. Without an ID,
each request creates a Project, even if the names match.

The first Project creates the built-in `coordinator` Bot with available model
defaults from Dex. A pre-existing Bot with that ID blocks setup. Both built-in
IDs are protected from deletion. Each Project has a separate Main Session
with key `project:<id>`. Only the Bot's own `main` key grants Bot Main access.
Creation commits the Bot, Session and Project together without a model call.

The shared Coordinator reports `settingsReadOnly: true` in Bot details and lists.
Its saved settings, Bot memory, summary and integrations remain available.
Bot-level writes (including template updates) fail with `ErrCoordinatorReadOnly`
before they change data, and the `bot_list` tool hides read-only shared
Coordinators while `GET /api/bots`, `bot_get`, and Project routing keep their
normal behavior. Use Project instructions and memory for local guidance. Select
a model in the Session. Global settings and converted Projects' private storage
keep their existing scope.

Use `GET /api/projects` to list Projects. Use `GET` or `PATCH` on
`/api/projects/{projectId}` to read or change a Project. A rename preserves
both `id` and `mainSessionId`. Set `icon`, `description` or `instructions` to
an empty string to clear the field.

Omit `workdir` to leave the selection unchanged. Supply both `runnerId` and
`path` to change it. Use `local` or the exact ID of a registered SSH or
outbound Runner. A directory must exist on that Runner. An empty path
selects the Bot workspace on that Runner. For example,
`{"runnerId":"local","path":""}` keeps Local selected. Set both strings
to empty to clear the selection.

Open a Project through its `mainSessionId` on the Coordinator. The server
checks the stored Project and Session before it admits user input. A Project
uses Coordinator instructions plus Project instructions. Its memory tools
and index use `agents/project-<id>/` and the read-only [summaries](#memory). Project Main
does not grant Bot Main permissions. Message, clear, compact, continue and
fork requests reject a supplied `projectId`.

### Convert a Bot to a Project

In Bot settings, select **Preview conversion**. Dex shows the proposed
Project name and the work that will move. Cancel to leave the Bot unchanged.
Select **Convert to project**. Dex waits for active work, transfers the
work, and opens the Project Main. The default Bot and Coordinator cannot
convert. A name conflict adds a number to the new name.

Use `GET /api/bots/{botId}/conversion` to read the preview. Send its
`sourceId` and `digest` to `POST /api/project-conversions/{requestId}`.
Use a canonical UUIDv7. Save the request ID before you send the request.
Repeat the same request if you lose the receipt. Dex returns 409 if the ID
already has different input. Use GET on the same path to check progress.
Dex checks the preview at confirmation and again in the transfer transaction.
If a binding, permission, setting or proposed name changes, the request
expires. Review the new preview and use a new request ID. Use DELETE on
the receipt path to cancel a draining request. After the transfer commits,
DELETE returns the current receipt. If conversation ownership conflicts,
Dex rolls back the transfer and expires the request. Correct the conflict
before you request a new preview. A temporary error leaves the request
available for retry or cancellation. At startup, Dex restores committed
transfers before scheduling. The worker retries uncommitted requests
without blocking other Bots.

Conversion copies the Bot instructions exactly into Project settings. Edit or
clear them there. The next native or CLI turn uses the Project copy once.
Other Bots keep their own instructions. Work in other Projects still uses
the original execution profile. The original Main Runner and path become
the Project defaults. Existing Sessions keep explicit locations and prior
Local executions stay on Local.

At startup, Dex checks each older completed conversion once. It verifies
the receipt, creation hash, storage, execution profile and Main bindings.
It accepts an identical nonempty copy or fills an empty field when creation
and update times match and the other settings are unchanged. Millisecond
timestamps cannot detect an edit and clear in the creation millisecond.
Dex restores a missing location only if it can reproduce the preview digest
with the original Main identity. Otherwise it keeps the location unchanged.
Conflicts retain the previous behavior. Warnings identify the request and
field status without instruction text or paths.

Dex keeps the Main Session ID and its execution ID. If the Bot has no Main,
Dex creates the Project Main. The transfer transaction binds the Sessions
to their storage keys before it deletes the source identity. It leaves work
in other Projects in those Projects. It keeps the original Task entries.
Only the Main of the Task's Project can manage a transferred Task as Main.
Ordinary Bot deletion still removes its execution records.

## Settings

Bot Settings keeps one draft per Bot. The sidebar shows which Bots have a draft.
The editor accepts up to 96,000 UTF-16 code units (expanding if migrated text is
longer). The HTTP request limit is 1 MiB for Bot create and update requests. A
failed save keeps the draft. An OAR input that exceeds the host limit fails
without truncation.

Each Bot has one `instructions` text shared by all of its Sessions (Main,
normal, children, Task delivery, and Automation). New Bots start with empty
instructions unless the caller supplies them or selects an optional built-in
versioned template (`GET /api/bot-templates`: `assistant`, `coder`,
`researcher`) via `templateId` on `POST /api/bots` or `bot_create`. Creating
from a template copies its text into `bots.instructions` and records
`template_id`, `template_version`, and `template_hash`; runtime injects only
`bots.instructions` once, and Dex never auto-creates Bots from templates.
Ordinary edits and renames preserve the template link and report
`templateCustomized: true` when saved instructions differ from the applied
baseline. `PUT /api/bots/{botId}/template` supports `link` (never overwrites
instructions), `unlink` (keeps instructions), and explicit `apply` (upgrade or
restore default guarded by `templateId`, `expectedVersion`, and
`expectedInstructionsHash`, returning `409` on concurrent edits). Bot-to-Project
conversion copies `template_id`, `template_version`, and `template_hash` to
`execution_profiles`. Dreams use only the privacy and language rules in
`instructions`. Omitting `instructions` on update preserves its value. An empty
string clears it. `bot_list` hides shared read-only Coordinators and shows only
the first line of `instructions`. Use `bot_get` for the full text.

The web UI edits all settings.
[`settings.Service`](../../internal/settings/settings.go) owns providers, model
checks, and the access token. [`bot.Service`](../../internal/bot/bot.go)
owns Bot settings and activity. `session.Service` saves
session settings with an injected validator. Each platform adapter owns its
channel settings. Settings passes provider credentials directly to the engine
catalog. Application settings and MCP declarations stay in `control.sqlite`.
Skills use files.

The settings tables apply changes as follows:

| Setting                                 | Table                                           | Applied by                                     |
| --------------------------------------- | ----------------------------------------------- | ---------------------------------------------- |
| Bot model, thinking level, instructions | `bots`                                          | the next `submit` of each session              |
| Session model, session thinking level   | `sessions`                                      | the next `submit` of that session              |
| Providers                               | `providers`                                     | the engine catalog, and again at process start |
| Telegram credential, allowed users      | `telegram_settings`; managed token in the vault | a restart of the bot                           |

`PUT /api/bots/{botId}` saves the name with the other bot settings.
The API trims spaces, then accepts 1 to 40 Unicode characters. The web uses the saved name in
the sidebar, the timeline header, and the composer.

Select the thinking level with the primary model. Default stores an empty string.
Explicit `off` requests no thinking when the model supports it. A model change
clears the previous level. A fallback uses its own default. Sessions inherit
the Bot model and level together. An explicit Session model uses its own level. A saved Session
override applies at the next admission, including channel input on Main. The
Main Web page has no Session model control. The API accepts settings on
writable Sessions and Automation transcripts. An Automation that reuses its
Session uses those settings. The thinking levels and
the `reasoning` and `input` of a model come from model metadata; the model adapter sends the nearest level that the model
supports, and `off` to a model without reasoning.

Add provider instances in **Settings → Providers**. Each instance has its own ID,
name, endpoint, protocol, and credentials. Select a model from a saved instance.

- **Directory** copies the endpoint from models.dev. New connections use
  **Automatic by model**. Select a protocol under **Advanced** to use it for all
  models, even when it matches the directory default. Saved connections without
  a recorded selection keep their previous behavior.
  An empty model list uses the directory entry for the saved directory ID.
  Select models or enter model IDs to set an explicit list. Dex keeps Bot and
  Session bindings when a directory model disappears.
- **Generic** takes a base URL, a protocol, and an optional API key for local
  servers. For OpenAI-compatible and Anthropic connections, an empty model list
  starts discovery. To use Azure OpenAI or Amazon Bedrock with Generic, enter at
  least one model ID.
- **CLI** runs the selected runtime on the saved Runner.

The [AI package](../../harness/ai/catalog.go) owns the models.dev directory.
The package also defines connection fields, protocol selection, credential
mapping, and HTTP model discovery. The host supplies the cache path, starts a
refresh, and controls credential access. A standalone caller can
[select models offline](../../harness/ai/catalog_test.go) without starting Dex.
For a saved provider, explicit model settings take priority over discovery
data, directory capabilities, and defaults, in that order.

The build fetches and validates a compressed directory snapshot. If the fetch
fails, the build uses a bundled snapshot. At startup Dex can also load a newer
complete local cache. Dex refreshes the cache after 24 hours and retains the
last valid directory when a refresh or cache write fails.

Dex uses the saved connection and credentials for requests. Changing the
endpoint or authentication target requires a new key when the instance has a
saved key. Discovery and model requests stop at redirects. A directory refresh
can change the available models and their capabilities.

For session tools, custom `openai-responses` providers send `strict:false`.
This keeps optional parameters optional at Responses endpoints.

The engine keeps provider configuration and credentials in memory through its
model catalog. The settings service registers saved providers at process start
and discovers dynamic models in the background. Each network request has a
30-second deadline. A settings change keeps each unchanged provider and its
models. Changed providers cancel their previous discovery. Only the current
provider's discovery can supply its models and error. A cancelled HTTP request
ends that request's wait; discovery continues until completion, replacement,
deletion, or shutdown.
Provider errors do not expose secrets. A custom provider whose model discovery
fails stays saved; the API returns the failure. Saving the same settings retries
a failed discovery. The bot has no model until the user chooses one. New message
admission requires a selected model. Receipt
recovery first looks up the native request ID, so clearing or changing the
current model cannot replace an existing native answer.

## Memory

The memory is a git repo in the
[Agent Memory Repo](https://github.com/AgentMemoryRepo/agentmemoryrepo) format
at `<data dir>/memory/`. Each prompt section and tool call resolves the stored
Session by execution ID and executing Bot. A failed lookup grants no access.
Child and Task Sessions use their own Project and executing Bot.

- **Projects.** Both API and Connected OAR inject up to 4 KiB from the Project
  index and up to 1 KiB from each read-only summary. Dex masks Vault values
  before it truncates text at UTF-8 boundaries. The Project index uses
  `agent-memory`. The two summaries use `memory`. No original Bot or Global
  index enters the Project. Project facts take precedence over Bot facts,
  then Global facts. Memory grants no authority. Project tools default to
  the Project root. Only explicit summary scopes can read or search outside
  it. All writes stay in the Project.
- **Sharing.** The reserved directory `agents/.project-shared/` contains
  `global.md` for Owner preferences and `bot-<botId>.md` for role experience.
  Each file starts absent. All Projects can use Global and the current Bot's
  summary. Ordinary Sessions and Dreams can maintain them without Owner
  confirmation. They must select `global_summary` or `bot_summary` and path
  `SUMMARY.md`. Legacy paths cannot access them. Bot deletion removes that
  Bot's summary.
  The model decides what to share. It can misjudge sensitivity or scope.
  Dex checks the complete result of writes and edits for links, credential
  patterns and known Vault values. These checks cannot detect all private
  facts. The [memory guide](../../internal/engine/builtin/dex/references/memory.md)
  limits sharing to stable, non-sensitive guidance that applies across
  Projects. The model must honor requests to keep information private and
  omit uncertain items.

- **Ordinary reads.** The [`memory` extension](../../internal/engine/memory.go) adds
  shared `MEMORY.md` and the Bot's `agents/<botId>/MEMORY.md` to the prompt.
  API requests show up to 16,000 UTF-16 units from each index. Connected OAR
  uses the same path rules as `memory_read` and masks Vault values. Each OAR
  index has a 4,096-byte limit that includes the truncation notice.
  The later `memory-context` extension adds the Bot ID and, outside Dream
  sessions, the session's `source`. Use `memory_search` to find entries and
  `memory_read` to follow links or read a full index.
- **Write.** The Bot uses `memory_write` and `memory_edit` on the control host.
  When input settles, the engine commits edits as `Update memory from <source>`.
  Concurrent edits can share the first settling Session's commit. On open,
  the engine commits edits left by a crash. Dex does not synchronize the repo.
  The source is
  `dex:<agentId>/chat/<sessionId>`, or `dex:<agentId>/dream/<dreamId>`.
  Use `scope=bot` for new ordinary notes and `scope=global` for shared facts.
  Without scope, ordinary paths retain their original root and
  `agents/<botId>/` selects the Bot. Explicit scopes reject conflicting paths.
- **Dream.** The [scheduler](../../internal/scheduler/scheduler.go) runs [`dream.Dreamer`](../../internal/dream/dream.go)
  at start and then every hour. The schedule only causes a check; the
  `dreams` table decides. One Dreamer checks every bot. When a bot has a
  model, none of that bot's submissions are pending, no dream is pending
  across all bots,
  the last dream started 24 h ago or more, and the oldest settled message that
  no dream read is 24 h old or more, the check starts a dream. A dream is a
  hidden session identified by its `dream` submission. Its system prompt holds the dream
  instructions and the privacy and language parts of the bot instructions.
  The Dream digest and `memory_source_read` exclude Project Sessions.
  Its message holds the new messages as JSON lines, in settle order, with
  local times: up to 500 messages or 100,000 bytes. A text longer than 4,000
  characters keeps its first 3,000 and last 1,000 characters and is marked as
  cut. The bot adds what repeats across its sessions. It tidies its own folder
  and shared entries whose session sources all belong to it. Entries with other
  bots' sources, including mixed sources, can only gain `uncertain: yes`.
  Ordinary shared entries with no session source stay unchanged.
  Dream also maintains the two summaries. It reads the target before each
  change, makes a minimal edit and keeps unrelated entries. It paraphrases
  individual points without source links. It must never copy original text
  or migrate notes in bulk. The
  `dreams` table records the last message that each dream read; the next dream
  starts after that Bot's newest done dream. A failed or interrupted Dream
  leaves that cursor unchanged for the next eligible check. `memory_source_read`
  can read the original text of a cut record selected for the current Dream.

## Bot tools

`bot_list` reports `runningSessions` from `BotRunningSessions`: the sessions
of the Bot with a pending input, Main included. A count above zero blocks
`bot_delete`. Other active work can also block deletion. The sidebar's
`activeSessions` is a different count and leaves Main out.

The app selects the `bots` and `bot-manage` extensions at admission. Main and
writable Web Sessions, including children, can use `bot_list` and `bot_get`.
A dedicated Automation conversation has only the read tools. Dreams do not
get Bot management tools. Tool visibility does not grant authorization.
`session.Service.ToolBotCaller` rechecks the caller in control: `bot_create`,
`bot_update`, and `bot_delete` require a direct user `message` in that same
Main or writable Web Session. A delegated input cannot change a Bot, even
in a Session that also accepts direct Owner messages. A user origin is an allow-list:
`web`, `telegram:`, `feishu:` and `wechat:`. `bot_create` and `bot_update` replay
as unsafe, because they have no receipt. A tool that PiG interrupted returns an
interruption error, and the model reads the list again.

`bot_delete` saves a question and ends the turn. It must be the only call in
its round. The question names the target Bot and warns about unknown processes
that Dex cannot safely signal. The Owner checks such processes before
approving. If the records change, the Owner must answer a new question.

The shared receipt path reserves the target before it starts the SQLite
transaction. It checks the stable Bot ID, exact approval text (except surrounding
whitespace), and Owner origin in that transaction. An approved answer commits
the deletion, its cleanup receipt, and the answer outcome together. Replaying
that message does not run deletion again. A decided action answer cannot be
withdrawn or reopened.

## CLI account quota

The Owner API reads quota from the workspace model catalog. Each saved CLI
registration has an opaque generation. Provider changes publish both Board and
Settings events, including deletion of the last provider. Unchanged registrations
keep their generation. A replacement registration or Runner enrollment discards
old readings, errors and queued results. An external CLI login change has no
event or account ID in the usage protocol. Refresh after a login change.
An unsupported CLI needs a new registration or a control process restart.

`GET /api/settings/providers/{providerId}/quota` accepts a generation and a mode.
A generation mismatch returns 404. The default mode (`other`) uses a 30-minute
snapshot. `current` uses 10 minutes. A window reset after the last check makes
the snapshot due. `refresh` bypasses freshness and failure backoff. All probes
have a 30-second cooldown after completion. `cached` never starts a CLI.
A failed probe returns 400. A cached read can still return the last success
with `checkedAt`, `failedAt` and `retryAt` in Unix milliseconds. Automatic retries
wait 10, 20, 40 and then 60 minutes. A rate limit is a successful reading.

The catalog shares one job per registration. It runs up to two probes across
Runners and one per Runner. Manual requests promote pending jobs. When the last
subscriber leaves, the catalog drops pending automatic jobs. An active probe
finishes under the CLI timeout and cleans up its temporary directory.

### OAR provider groups

In **Settings → Providers**, add two or more accounts that use the same OAR
runtime to a group. Select a model from any member to use the group. Dex checks
the members in order before each turn and skips accounts that cannot run the
selected model and effort. A current usage window at or above the group
threshold (95% by default) or a current account rate limit skips the account.
Unknown, expired, or reset usage does not block a turn.

Dex keeps the workspace on its original Runner. A member on another Runner
requires the Dex MCP bridge to access that workspace. Dex passes conversation
history when it opens an OAR session with another member. After an input starts,
Dex never sends it to another member. A synchronous, typed quota refusal permits
another member only if Dex closes and resets the first session successfully.
Codex through OAR 0.159.1 uses the usage check before input.

### Tool models

In Settings, open Providers and add a directory instance with an explicit
endpoint. Open Settings, then General, then Global tool models. Each
operation starts off. A global choice applies to every Bot that inherits
that operation. Calls can incur charges. New Bots inherit each global choice.
Existing Bots, including the default Bot, start with each tool off after
an upgrade. Select Global to opt in.

In Bot settings, open Tool models. Choose Global to follow that setting,
select an instance and model to override it, or select Off to block the
operation. This also applies to the default Bot. Deleting an instance turns
its overrides off. It cannot switch a Bot to a global provider. These choices
do not change chat, fallback, or Telegram speech settings.

Decision choices use the protocol fixtures for OpenAI (`gpt-6-luna`),
Google (`gemini-decision-2`), and TypeSafe (`jev-latest`) when the directory
contains that provider. Media requires an OpenAI-compatible HTTP protocol.
The selector reads dedicated entries from the local directory. With the
bundled offline OpenAI directory,
it also supports [image generation and edits](https://developers.openai.com/api/docs/guides/image-generation)
with `gpt-image-2`, [transcription](https://developers.openai.com/api/docs/guides/speech-to-text)
with `gpt-4o-mini-transcribe`, and [speech synthesis](https://developers.openai.com/api/docs/guides/text-to-speech)
with `gpt-4o-mini-tts`. Check account access before use. Dex sends no test
request. The first tool call can incur charges.

The Bot stores each choice separately in control.sqlite. Image access is
limited to the operations available when you save the choice. Clear and
select the model again to grant a new operation. Removing an instance clears
its bindings. Changes revoke old grants immediately. An open Bot loads new
grants when it is idle. The host checks the binding and its revision before it returns
the provider configuration. A binding alone cannot install a tool.
