# Execution

This document describes the native execution boundary, background commands,
and transcript subscriptions and history.

## Native execution boundary

`internal/engine.Bots` owns one concrete execution service. Business code
uses typed Go calls and `Ref{BotID, ID}`. An execution ID names a PiG
conversation in the shared execution store, while a session ID names a
business record in `control.sqlite`. `sessions.execution_id` connects the two
records. Every `Ref` lookup checks `BotID` against `conversation_owners`.

- `Create` creates the execution conversation. `Submit` durably admits an
  input with a stable request ID and returns a `Submission`. `Submission.Wait`
  waits for the outcome. Canceling that wait does not cancel the execution.
- `Abort`, `CheckIdle`, and `Reset` operate on one execution reference. Reset
  uses a stable request ID. `Recover` registers child sessions that must
  be isolated before Harness scheduling resumes.
- `History(ctx, ref, before, limit)` returns typed `History`.
  `Detail(ctx, ref, entryID, itemID)` returns one item with its full output. `Watch(ctx, ref)`
  returns a typed initial `Snapshot` and an `Events` channel. `Watch.Close`
  cancels only that subscription. `Quiesce` and `Resume` control maintenance
  admission. Reload does not use them. `Close` ends resource lifetime.

The engine serializes input, reset, and abort operations per execution. Native
input metadata contains request ID, original content, origin, attachments,
source, and optional turn ID and title of a result. The engine stores display
facts in `dex.user`, `dex.session_result`, `dex.wake`, and `dex.task_wake`
entries. The three internal input kinds project as `session_result`, `wake`,
and `task_wake` transcript items. `dex.withdrawn` entries preserve
queued inputs that Stop removed. Withdrawn entries contribute no model text.

The engine does not import the HTTP API package. Frontend `Item`, `Event`,
`Retry`, and `History` types live in the engine and keep the HTTP JSON field
names. JSON encoding occurs at the HTTP boundary. The engine has no internal
serialized protocol or backend subprocess. The plugin host uses the native
Go code mode sandbox (`harness/codemode`) only for plugin scripts.

The root Go package `harness` owns scheduling, recovery, and tool execution.
The host can supply a compaction hook. Otherwise the agent model summarizes the
selected messages. The checkpoint pins the model and entry range. The session
records model attempts and tool usage in each conversation’s `pi.usage` document.
A fork starts with an empty ledger. Costs come from reported usage.

An extension registers versioned tasks by name. A phase runs outside the storage
lock and returns a transaction that stores its checkpoint with any child tasks.
Missing definitions and incompatible versions block execution until a registry
change. An abort drains child tasks before the parent cleanup runs. A phase can
run again after a crash. Use a durable memo and an idempotency key for external
effects. A memo alone cannot make a remote write atomic with a local commit.

`harness/durable` defines the session and transaction contracts.
`harness/durable/storage/sqlite` implements these contracts on SQLite. Dex
opens one shared store on `control.sqlite`; the upgrade importer opens legacy
split stores at durable schema v4 (`OpenUpTo` stops strictly at its target
version).
Use `:memory:` for a temporary SQLite index. The JSONL adapter uses this index
for reads. It writes task and document records before a commit marker in
`main.jsonl`. Give each directory one writer. A read-only open loads a snapshot
without repairing incomplete tails. Recovery loads the log into memory.
A read-only viewer opens both the SQLite store and the harness with `ReadOnly`.
The viewer can inspect records and watch local snapshots. It does not resume tasks.
A host that supplies `OnWake` owns the alarm for sleeping tasks. Call `Resume`
when the alarm fires. Without this callback, the scheduler uses `SetTimer` or Go timers.
`harness/ai` handles protocol streams. The engine supplies model IDs and credentials.
`harness/codemode` runs scripts and connects durable tool calls to the sandbox.
`harness/env` defines file and process access. `harness/tools` provides built-in tools.
Tool argument repair runs before hooks and schema validation. Recovery uses the saved arguments.
Code Mode can wait up to one minute for tools in a pending namespace. A namespace
declaration grants no access. The current agent must allow the nested call.
`harness/mcp` owns the MCP client and OAuth protocol. Dex provides credentials and checks access.

Local processes and paged reads use `harness/env/node`. The host supplies the SSH
target and host-key policy to `harness/env/ssh`. The Dex Runner uses its own
Outbound session after SSH connects. `harness/env/remote` speaks the pi-env
daemon protocol on a separate connection. The file adapter requires a POSIX
daemon. The caller owns the connection and must reconnect after disconnect.
Search requires the daemon to advertise `search`. Set `PI_ENV_TEST_DAEMON` to
the executable path to run the daemon integration tests.
The caller must explicitly open HTTP access and set its redirect policy.
This requires a daemon with the `http` subcommand. Closing a kept terminal
attachment leaves its process running. Use `CloseTerminal` to end it.

Before changing the Code Mode module version or sandbox fingerprint (including the
heap limit), stop admitting scripts. Let active scripts and their nested calls finish
on the old runtime. Check that the task graph has no live Code Mode calls and that
history contains their final results. Reconcile any unknown external effects before
retrying. Recovery reuses a stored final result even if the sandbox changed. Without
a stored result, a version or fingerprint mismatch produces a visible tool error.
Old journals can omit an empty argument object. Recovery accepts `{}` only for a
non-global tool when its nested task receipt confirms the name and empty arguments.
A missing receipt or changed call produces a replay error.

The engine registers each provider with its configured key and model IDs.
Server requests never read keys from the host environment. Each discovery
request updates only its own provider instance. Replacing a provider
cancels discovery. Shutdown waits for outstanding requests. Scripted
models live in `harness/ai/aitest` for tests and the faux server.

The local and remote file tools use binary readers, line scans, and
directory listings. Conversation `Watch` reads durable progress. It does
not use filesystem notifications. SSH and Outbound share the Runner
client. The standalone SSH helper uses only the Go standard library.

One `Bots` engine opens one shared Harness with `OpenHarness` on the shared
`control.sqlite` store (`ensureShared`). `OpenHarness` loads persisted SQLite
state without starting the task scheduler. The first `Resume` starts the
scheduler worker; later `Resume` calls only wake it.

Bot isolation uses Dex ownership in the shared store, not separate Harness
instances. `Options.Resolve` maps each `conversation_id` to its owning Bot
through its required direct `conversation_owners` row (`resolveOwner` rejects
a missing row). `parent` and `owner` links are only checked to equal that
direct owner, never to derive it. `Options.Resolve` then returns that Bot's
`Dependencies` as an immutable per-conversation snapshot:
`Models` (`modelsFor(botID, store)`, bound to that Bot and its `owned` check),
`Registry` (the Bot's extension, MCP, skill, Vault, and memory tool registry),
`Settings`, and `Decisions`. `Env` and `ResolveMedia` also resolve through the
owner Bot. `PrepareConversation` resolves and caches these dependencies before
conversation operations and task phases read them. The `Changes` channel wakes
scheduling after Bot resource updates. `ReleaseConversations` drops cached
dependencies and contexts for released conversations.

Recovery and startup keep the one scheduler paused until isolation finishes.
`Bots.Recover` registers recovery references and input withdrawals and fails
once a Bot resource open has started. `HoldScheduling` holds shared scheduling. In startup,
`internal/app` runs `RecoverSessions` (which calls `Recover`) and then
`StartScheduling`. `StartScheduling` applies all `withdrawNative` calls and
`isolateConversations` (withdraws queued inputs and aborts isolated tasks)
before it releases the hold and calls `Resume`. A cold Bot open loads the Bot's
`botResources`, applies its pending withdrawals and isolation, publishes its
resources, and then calls `Resume`. `CloseBot` checks `nativeBusy` only for that
Bot's owned conversations and closes only its loaded extensions and
environments. It keeps the shared store and Harness open. After a Bot delete
transaction commits, `ForgetConversations` calls `ReleaseConversations` and
`CommitClose` evicts and closes only that Bot's idle (`!h.active`) DexOAR
handles (`pool.evictBot`).

### Converted Session storage

The Coordinator owns each converted Session and its conversation. Dex
uses the Session binding for the first input. Creation and fork bind the
conversation owner and execution profile in one transaction. Each upload
request uses the Session ID to select the workspace. See
[Bot conversion](bots.md#convert-a-bot-to-a-project).

A delegated Session follows the Project of the root Session. If the executor
converts first, `execution_domains` keeps the delegation separate from the
executor's Project. The child has no Project until the root converts.
At that point, the binding keys follow the root into its Project. The
executor keeps its runtime, grant snapshot and bound Automation. Neither
conversion changes which parent can send a turn or receive its result.

While a Bot exists, settings come from `bots`. The row in
`execution_profiles` holds the resource key and the notification reference.
The transfer reads the latest settings in the same transaction that deletes
the Bot. Only a Project storage binding can expose the retained profile to
the engine. The key cannot create a new Bot or Main.
After the first conversion request, Dex blocks a schema downgrade that
would drop the input queue or expose the private profile as a Bot.

When a grant changes, new Project inputs wait for the runtime to load the
updated grants. A reload failure keeps admission closed. Work already sent
to an external service can still finish.

A storage key can serve Sessions in several Projects. Each existing Project
has a separate resource key for the source. Dex maps the conversation ID
to the original profile and Project in `conversation_profiles`. The shared
Harness resolves tools, environment and models through that binding.
Compaction receipts use the original profile namespace. Conversion changes
`conversation_owners` and business bindings. It keeps all execution records
and IDs. Dex releases the affected conversation caches before it resumes
admission. It retries interrupted cleanup from the committed receipt.

For existing Projects, Dex records Vault and MCP references, plugin grants
and tool model revisions during the transfer. Loading a runtime checks the
references against the current configuration. A plugin call checks the
live grant again. A tool model call must match the saved revision. A new
grant on the source cannot add a tool to a different Project.

## Decisions in Go extensions

Set `Options.DecisionProviders` to the instances that trusted extensions can use.
Use the instance ID in `durable.ModelRef.Provider`. The decision model can be
different from the chat model. It does not need a chat registration.
The host can call `Harness.Decide(ctx, model, input)` directly without replay.
The loop makes no automatic requests. A decision does not grant permission
or add a tool to the model or Code Mode.

In a hook, task phase, or tool, call `api.Decide(ctx, step, model, input)`.
Pass the execution context so that abort cancels the request. An abort callback
cannot start a decision. The harness limits the text of decision errors in
task records and logs. Use `errors.Is` or `errors.As` to inspect the cause.
Do not log the underlying provider error. Check the error
and each named answer for refusal before you use it. The extension selects
the next action. The [external Go example](../../harness/decision_test.go)
runs with `mise exec -- go test ./harness -run TestUserDecisionRoute -v`.
It uses a local HTTP server and a faux chat model.

Use a stable step name per extension and logical round. Include the call ID
for separate tool calls. The task memo key hashes the step, model reference,
and input. Keep instance IDs stable across restarts. Only use public labels
for question and choice names because the memo stores the answers.
The memo excludes credentials and raw evidence. Normal conversation storage
still records submitted messages. A replay reads the first committed answer
for the same key. Errors do not commit an answer. Concurrent requests or a
crash before commit can cause more than one charge.

### Bot decisions

The engine adapter requires the Bot tool model settings and the Bot registration
that connects those settings to the engine. Without this registration the tool
is unavailable. The default is off.

1. In Settings, configure an OpenAI provider instance. This example uses `desk`.
2. In the Bot tool models, select `desk` and `gpt-6-luna` for Decision.
3. Reload the idle Bot. Start a new turn.
4. To disable the tool, turn Decision off for this Bot. Reload the Bot to refresh its catalog.

The adapter uses the effective binding from Settings. Settings selects the
source of that binding. A change from an inherited binding to a Bot override
must give the grant a new revision, even if both IDs stay the same.
The old CLI grant cannot use the new binding.

A native Agent calls `decide` with this input.

```json
{
  "state": { "ticket": "Duplicate charge" },
  "questions": {
    "billing": {
      "type": "bool",
      "instructions": "Is this a billing issue?",
      "criteria": { "true": "Payment", "false": "Other" }
    }
  }
}
```

A connected CLI Agent calls `tool_search` with `{"query":"decide"}`.
It then calls `call_tool` with the following request.

```json
{
  "name": "decide",
  "arguments": {
    "state": { "ticket": "Duplicate charge" },
    "questions": {
      "billing": {
        "type": "bool",
        "instructions": "Is this a billing issue?",
        "criteria": { "true": "Payment", "false": "Other" }
      }
    }
  }
}
```

Both calls can incur a charge. Read `answers.billing.refused` before you use
`answers.billing.probability`. The answer gives no permission to act.
The Bot supplies the instance and model. The script adapter checks the same
binding and uses the same input and answer format.

### Optional decisions in Code Mode

The host must explicitly set `codemode.ToolOptions.Classify` before it calls
`codemode.CreateExtension`. The default options do not register the hidden tool.
Use `codemode.DecisionClassifier(allow)`, where `allow` has this signature.

```go
func(context.Context, durable.ToolExecutionAPI, durable.ModelRef) bool
```

Check the current caller, provider instance and model ID on each call.
A nil policy disables the adapter. Keep credentials in the host configuration.
The script can pass only the two IDs in the model object. Code Mode stores
script source and results for recovery. Keep secrets out of them. The child
task, live slot and checkpoint receive a digest. The host holds the original
arguments in memory until the child consumes them or the call ends.

```js
const { answers } = await models.classify(
  { provider: "desk", id: "decision" },
  {
    state: { ticket: "Duplicate charge" },
    questions: {
      team: {
        type: "choice",
        instructions: "Which team owns the ticket?",
        criteria: { billing: "Payments", support: "Service" },
      },
    },
  },
)
return answers.team.refused ? "manual review" : answers.team.choice
```

Use a label map for `choice`, an ordered list for `score`, or meanings for
`true` and `false` for `bool`. The adapter sends the state as JSON text.
A provider error rejects the call. A refusal is a named answer.

The hidden child tool uses `ReplayUnsafe`. Code Mode replays a completed
journal entry without a second request. The host checks the current grant
before it returns a saved answer. Use `BoundDecisionClassifier` to bind answers
to a grant revision. A failed request with reported usage saves a failure
marker and the usage together. The runtime records valid provider
token counts under `Usage.Models[provider + "/" + id]` in the same transaction
as the first memo. It does not estimate cost or add a second tool charge.
Run `mise exec -- go test ./harness -run TestUserCodeModeDecision -v` to
check the script, recovery, permission changes and cancellation locally.

## Provider conversion

### Audio operations

Use `ai.ProviderConfig` with an OpenAI Completions or Responses connection.
Confirm endpoint support and permission to send the content before the call.
Declare each wire model ID in `ModelConfigs` with `Operation: ai.Transcription`
or `Operation: ai.SpeechSynthesis`. These entries stay out of chat registration.
For directory discovery, set `CatalogOptions.SourceURL` to
`https://models.dev/api.json?type=all` and use a separate cache path.
Call `SyncIfStale`, then select entries from `catalog.AudioModels(directoryID)`.
The default chat feed can omit dedicated models. A dedicated entry must have a
matching type and input and output modalities. The models.dev chat flags `AudioInput` and `AudioOutput` describe upstream
modalities only. Older snapshots can omit both flags. A model name or a chat
modality cannot enable a file upload.

`Transcribe` sends multipart data to `/audio/transcriptions`. Set the file name
and reader in `TranscriptionInput`. The language is optional. The default
upload limit is 20 MiB. The JSON reply limit is the smaller of 64 KiB and the
upload limit. `Synthesize` sends up to 4096 characters and a voice ID of up to
256 bytes to `/audio/speech`. It accepts PCM WAV files with explicit chunk
sizes up to 32 MiB. Use a context deadline for both calls. The client rejects
redirects and sends no automatic retries. If `errors.Is(err, ai.ErrAudioOutcomeUnknown)`
is true, the provider may have processed the request.

Run the [local example](../../harness/ai/audio_test.go) with
`mise exec -- go test ./harness/ai -run ExampleProviderConfig_Transcribe`.
It uses an isolated HTTP server and a single PCM sample.

### Image operations

Use the same OpenAI connection and directory feed as for audio.
Select entries from `catalog.ImageModels(directoryID)` and copy the approved
entries to `ProviderConfig.ModelConfigs`. The directory must declare type
`image`, text input and image output. Image input also enables editing.
For manual configuration, use `ai.ImageGeneration`, `ai.ImageEdit` or
`ai.ImageGenerationAndEdit`. Chat image input alone enables neither operation.
If the directory lists chat and image operations for the same wire ID,
the chat entry stays available. A directory update cannot grant editing
permission to a caller that enabled only generation. A manual model ID has
one configuration slot. Use separate provider instances for conflicting overrides.

`GenerateImage` posts JSON to `/images/generations`. `EditImage` posts the prompt,
model and one PNG file to `/images/edits`. Confirm permission before you send
the image. Use a context deadline. Prompts can contain up to 32000 characters.
The client accepts one inline `b64_json` PNG in a JSON response up to 24 MiB.
Input and output PNGs must fit within 16 MiB and 4096 pixels per side.
The client rejects URL-only replies and redirects. It never retries.
If a request fails after transmission, check provider usage before you retry.

Run the [local example](../../harness/ai/image_test.go) with
`mise exec -- go test ./harness/ai -run ExampleProviderConfig_GenerateImage`.

### Media in the Agent Loop

Run `mise exec -- go run ./harness/examples/media` for a
[local Go host](../../harness/examples/media/main.go). It uses temporary
SQLite storage, a faux chat model and a loopback HTTP server.

The Bot media extension uses a separate model selection for images,
transcription and speech. The Agent and CLI use the same tools. Use
`tool_search` and `call_tool` in the CLI. Pass `text` to `image_generate`.
For `image_edit`, also pass the PNG upload ID as `uploadId`.
For `audio_transcribe`, pass the PCM WAV upload ID as `uploadId` and
an optional `language`. For `audio_synthesize`, pass `text` and `voice`.
The tools return a Bot upload ID or the transcript. Only the current Bot
can supply uploads. A change to the selection invalidates the old grant,
including saved image receipts and queued calls. A pending media call from
an older version without a binding cannot run. CLI Code Mode checks each
used grant again before returning output, a value or an error.

The speech client accepts WAV responses up to 32 MiB. Bot uploads have a
20 MiB limit. A larger valid response means generation succeeded but delivery
failed. Dex returns no upload ID and does not retry. The provider can still
charge for generation. A binary WAV response has no usage report, so usage
remains unknown.

Set `Options.ResolveMedia` to check current consent, conversation, task,
instance, model and operation. Return a trusted provider with the model in
both `Models` and `ModelConfigs`. Deny access if consent expires. The resolver
also runs before a task reads a saved result. Direct `Harness.Media` calls
have zero task and conversation IDs. They return usage to the caller and
have no task ledger. Use `api.Media(ctx, step, ref, input)` in a hook,
task phase or tool for recovery. Use the task context and a distinct step
for each logical round.

Pi [image calls](https://github.com/earendil-works/pi/blob/6549fef836a13f6e9e8a073761c809616e5dd19a/packages/durable/src/codemode/models.ts)
use a hidden tool. To enable the same path, install the Code Mode extension
with `ToolOptions.GenerateImages: codemode.GenerateImages`. Pass only
`{provider, id}` and `{input: [{type: "text", text: "cat"}]}` to
`models.generateImages`. Add one `{type: "image", mimeType: "image/png", data}`
block to edit a PNG. Read `output[0].data` as base64. Each inline block
has a 256 KiB base64 limit to bound sandbox transfers. An oversized
provider response can still incur a charge. Use the Go API for larger images.

Code Mode validates the blocks and hands them to the hidden child in memory.
The task input, live slot and checkpoint carry a digest. The call log omits
arguments. Only the child memo holds the generated PNG. The nested receipt
and journal refer to that memo. Each delivery checks the parent task,
conversation and current provider permission, including after restart.
If the upload is lost before execution, the call can fail. This avoids a
second file store or a durable copy of the prompt and reference image.
An old inline result without a trusted reference cannot be replayed.
Scripts can still explicitly include data in their source, output or store.
Treat these as conversation data.

Like [pi-voice](https://github.com/earendil-works/pi-voice/tree/970ef029),
the example enables voice through a separate extension. The host supplies
WAV bytes and a voice. No script receives file access or an audio global.
Use the provider API above for other upload names.

The task stores a hash of the step, model and input as the memo key.
A durable claim precedes dispatch. A crash between the claim and the
result commit leaves an unknown outcome even if the request never left
the process. A repeated call returns `ErrMediaInterrupted` until a result
exists. Check provider records before you authorize a new step. The host
never retries or switches instances automatically.

Input validation errors, explicit HTTP rejections and invalid responses
save a safe failure. Repeating the step returns that failure without a new
request. Transport errors, incomplete reads and server errors leave the
claim unresolved. The result or failure and any reported usage commit
together, including when the PNG or transcript is unusable.
Image and transcript JSON
can report token counts or a numeric cost. Binary speech and duration-only
replies have no token or cost record. A reported zero creates a record.
The aggregate sums reported fields only. It cannot distinguish missing
fields within a partial record. Media calls do not consume chat turn
limits. Enforce any separate media allowance in the host.

### Chat conversion

The three chat HTTP APIs in `harness/ai` use RelayKit v0.3.9. The harness maps
the transcript to a Responses request once. This input supports call IDs
and image tool results. RelayKit selects Chat Completions, Responses, or
Anthropic Messages with `ConvertRequest`. The harness supplies model limits,
thinking budgets, and endpoint options. The media resolver accepts inline
images only.

The AI registry requests JSON for `CompleteSimple` and SSE for
`StreamSimple`. The response content type selects the decoder. RelayKit
normalizes JSON with `ConvertResponse` and stream events with
`ConvertStreamResponseChunk` and `FinalizeStreamResponse`. The harness
maps Chat output to native events and usage. Same-format conversions
pass through RelayKit without a second protocol hop. A stream must supply
a finish reason before finalization. EOF alone cannot complete a tool call.

The safe tool policy rejects unsafe request conversions. Check
`AssistantMessage.Diagnostics` for reported losses, including unsupported
hosted tools. Responses input cannot replay signed thinking or the separate
tool error flag. Chat output cannot carry Claude thinking signatures.
Do not rely on signed thinking across tool turns. The harness does not
retry with a different converter. Bedrock retains its native Converse,
SigV4, and EventStream path. Dex owns credentials, HTTP, cancellation,
retries, model selection, and storage.

The [RelayKit license notice](https://github.com/QuantumNous/new-api/blob/5456425f98d8c64a5caedfd6e1398339c7edbc46/relaykit/README.md#许可证)
specifies AGPL-3.0. The [module](https://github.com/QuantumNous/new-api/blob/5456425f98d8c64a5caedfd6e1398339c7edbc46/relaykit/go.mod)
requires Go 1.25.1. The Dex module now selects moego v0.1.0-alpha.5
(previously alpha.3) and adds lo v1.53.0. Review license obligations
before distribution or deployment. This change leaves the Dex license
files intact.

## Tool registration

Business packages define the tool schemas, prompt sections, and handlers.
Use native extension descriptors and the engine tool call context.
`internal/app` supplies these extensions when the engine opens or reloads a
Bot's resources. The engine exposes each Bot's registry snapshot through
`Options.Resolve` only for conversations owned by that Bot, after the Bot's
recovery barrier allows `Resume`. The app
selects optional extensions by name before native input admission. Keep the
existing extension names because the durable runtime saves them with sessions.
In a new prompt baseline, Dex puts the extension guide and skill list before
the memory indexes. Working directory, Runner, and memory provenance sections follow the
indexes. The durable runtime keeps section positions from an existing baseline
until it writes a new one. Interactive turns have one role section: Main, work,
or Child.

Native Deferred registration supplies selected Plugin Tools to the model and
code mode. Connected CLI tool descriptors bind to those same registrations.
Each call checks current grants and the initiating turn before execution.
Plugin Tools use `ReplayUnsafe`. See [Plugin Tools](plugins.md#tools) for
discovery, eligible turns, and authorization.

`engine.BindTool` gives a tool its execution session and operation key. The tool
can resolve the initiating request and the other inputs in the run. The engine
owns the durable runtime lookups. Business storage and authorization stay in
each handler.

## Session Processes

A Session uses `monitor_create` with a command and no schedule for long
work. The call does not wait for completion. Use foreground `bash` for work that must finish in the current
turn. Do not detach work with `&` or `nohup`. See [Session Monitors](#session-monitors) for scheduled work.
[`internal/background`](../../internal/background/background.go) owns the
processes. [`internal/session/background.go`](../../internal/session/background.go)
binds each command to its session. The Local executor owns a POSIX process
group, so it can stop and sweep the group after the shell exits. Machine
executors use the Session's selected Runner through its execution
lease. See [Session Runner selection](sessions.md#session-runners). That interface
supports cancellation but does not give the control host a process group
that it can signal.

- The call starts the command and
  returns the ID and the output file path at once. It runs in a new session
  (`Setsid`), so the shell leads its own process group, with the environment of
  the bash tool of the bot. `env` and `vault` apply to this Process only. See
  [Secret vault](skills-and-integrations.md#secret-vault). Use `vault:NAME` for
  explicit references because dex stores tool arguments in the transcript. dex masks vault values in line events and end wake-ups. It
  leaves the output file as written. A conversation that has a working directory uses it as the
  working directory. stdout and stderr go to
  `<data dir>/agents/<id>/background/<background id>.log`.
- Wake `exit` (the default) sends one input when the command ends: the ID, the
  exit status, and the last 20 lines (at most 4 KiB) of the output. A command
  with this mode has a default timeout of 1800 seconds. Set an explicit timeout
  in seconds for longer work. A wait on a condition is a command that loops
  until the condition holds.
- Wake `lines` sends the stdout lines as events. dex reads stdout through a
  pipe, copies it to the output file, and batches the lines of one second into
  one input (at most 50 lines and 8 KiB, with a count of the omitted lines).
  stderr is not an event. The command ends at its exit or its timeout (5
  minutes by default, 30 minutes at most), and the session gets a last input.
  An omitted or null timeout uses the default for either wake mode. An explicit
  timeout replaces the default; the 30-minute maximum applies only to `lines`.
- Wake `none` sends no wake-up. Its default timeout is 1800 seconds.
- `monitor_list` shows active and recent Processes in the calling session.
  `monitor_stop` accepts the `command-` ID from `monitor_create` or `monitor_list`,
  including its prefix. It sends SIGTERM to the process group and then
  SIGKILL after 5 seconds if needed. It sends no wake-up.
- A command owns its whole process group. When the shell leader exits, dex ends
  the rest of the group (SIGTERM, then SIGKILL after 5 s) before it stores the
  final state. Once that sweep starts, dex sends no other signal to the group, so
  a late SIGKILL cannot hit a reused group ID. A short window remains between
  the end of the last member and the end of the sweep: dex accepts it. A stop
  that arrives during the sweep still sets the reason, so the final state is
  `stopped`. A stop that sent SIGTERM before the leader ended counts toward the
  5 s grace of the sweep.

A command is a Monitor row of kind `command` in `control.sqlite` (`monitors`):
the session, the starting input, the wake mode, the label, the command, the
working directory, the output path, the PID, the process group ID, the time that
dex recorded for the start (not an OS identity), the state, the exit status and
the reason. See [Session Monitors](#session-monitors). The state is `starting`, `running`, `exited`, `stopped`, `timed_out` or
`unknown`. The reason is `stop`, `shutdown`, `timeout`, `output_limit`,
`rate_limit` or `start_failed`.

The tool call key is unique. `monitor_create` stores the row in state
`starting` before it starts the process, then stores the PID and `running`. A
replay that finds any row returns it and never starts a process, so a crash
between the process start and the row write cannot run a command twice. After
the row is stored, the start checks the session again. If a stop withdrew the
session in between, dex stops the new command at once. The final state and the
end wake-up are one transaction, so an ended row always has its wake-up. A
failed write of a `lines` batch can lose that batch: dex does not retry it. dex
retries the end transaction up to 5 times with backoff (100 ms, doubling), then
logs the failure and leaves the row for the next start to mark `unknown`. If the
process started and its row cannot become `running`, dex ends the process and
keeps the row as `stopped` with reason `start_failed`, so the call key stays
used.

Outside Task delivery, a Process wake is a durable input of kind `wake` in the owning Session.
Monitors use the same kind. Its ID is `background:<id>:<n>` or
`background:<id>:end`, so a replay stores it once. It keeps the origin of the
input that started the command. A child command wakes only that child. Tools
that need a person's input reject command wake-ups. An input that arrives
while a turn runs queues like other input. A deleted Bot cannot receive a wake-up.
In Task delivery, line batches keep the originating Session and generation.
Exit results go to the responsible [Task decision](tasks.md#waits-progress-clock-and-main-wakes).

Stop, restart and limits:

- A stop of a session ends the process group of each of its commands. A stopped
  command sends no wake-up. A child session that keeps its run after a stop of
  the parent keeps its commands. Archiving a bot ends all its commands.
  Archiving a session does not.
- A graceful shutdown (`App.Close`) stops the process group of every running
  command (SIGTERM, then SIGKILL after 5 s), stores `stopped` with reason
  `shutdown`, and stores an end wake-up that says dex shut down, so the bot
  can start the command again. This runs before the database closes. dex does
  not restart a command by itself.
- Only a crash leaves a process behind. At the next start every `starting` and
  `running` row becomes `unknown`: dex cannot tell whether the process runs.
  dex does not stop an `unknown` command, because the OS can give the PID to
  another process. The row keeps the PID and the process group ID, so a person
  can check.
- Limits: 8 running commands for each bot, 64 MiB of output for each command,
  and 100 stdout lines in 1 minute for a `lines` command. A command over the
  output or line limit is stopped and the session gets a wake-up with a notice.
  The output limit is soft: dex checks the file size every 250 ms, so a file
  can pass the limit by what the command writes in that time.
- A `lines` batch has at most 50 lines and 8 KiB. dex counts a line over either
  limit as omitted. dex cuts a line longer than 64 KiB and continues with the
  next line.

## Session Monitors

All writable Sessions use `monitor_create`, `monitor_list`, and `monitor_stop`.
A Session can have 32 active Monitors and a wake depth of six. Pass the full
ID from create or list to stop. The prefix selects the scheduler or the
process supervisor; neither can act on another Session's Monitor.

`monitor_create` takes no kind. The arguments select it:

- `wait: true` and a `prompt` register a [Task dependency](tasks.md#monitor-dependencies).
  Manual waits have no timer. A trusted Event or a delivery check can
  release the dependency. Checks default to one day and have no run cap.
  Exit 75 permits a retry. An uncertain result pauses the check.
- a `prompt` with `at` or `delaySeconds` queues the prompt when due.
- `command` with `at` or `delaySeconds` runs on schedule and delivers the
  prompt on a trigger.
- `command` alone runs immediately. See [Session Processes](#session-processes).
- a trusted Event condition waits for an exact event. See
  [Tasks](tasks.md#waits-progress-clock-and-main-wakes).

For an ordinary reminder or check, set `prompt` and exactly one of `at` or `delaySeconds`.
Repeated checks use
`maxRuns` (1–100), `intervalSeconds` (60–604800 for multiple runs), and
optional `expiresAt`. Repeated and script Monitors can live for at most seven
days. A check command can use at most 8192 bytes. `env` and `vault: true`
require a command. Dex saves the flag and any explicit `env` references,
not the resolved values. Each check uses the Bot's loaded vault snapshot. A
Monitor with `vault: true` also gets secrets the Owner adds later, once the Bot
reloads.

The scheduler checks due rows in `control.sqlite` (`monitors`) in one serial
batch. A script uses the Session's Bash environment, Runner, and working directory.
It has 20 seconds and 16 KiB of combined output. Exit `0` records a baseline
on first success and queues a prompt only when the output hash changes. Exit
`10` queues a terminal prompt even if the hash did not change. For ordinary checks, any other
exit, timeout, or excess output stops the Monitor with a failure. Dex keeps
the hash, not the raw output. Each attempt counts. Checks do not overlap,
and Dex does not replay missed intervals.

A script claim survives restart. An unfinished claim records interruption
instead of running again. Dex saves a result, next due time, and any `wake`
intent in one transaction. The normal Session dispatcher admits wakes as
follow-ups. Dex checks current Session authority before admission.

Session cancellation, Clear, Bot deletion, and Monitor cancellation prevent stale
results from queueing. Stop a scheduled Monitor in the composer or
with `monitor_stop`. Cancellation withdraws the Monitor's queued inputs. A running check can finish within its deadline.
Cancellation does not stop a prompt already running. Main foreground Stop leaves Monitors active. Dex does not move a
check to another Session, Runner, or working directory.

### Composer Monitors

The Monitors icon shows a dot for active work. `GET /monitors` under the
Session returns active items first, up to three unconfirmed Processes, and
at most three completions across all types. The Web response omits commands,
labels, paths and output. Read-only Automation transcripts use the same list.
The global Activity view and channel delivery are independent of Monitors.

In a writable Session, **Show command** requests `GET /monitors/{monitorId}`
only for a check or process. It returns literal command text with
`Cache-Control: no-store`, without expanding variables or Vault references.
Closing the detail or leaving the Session discards the response.
**Stop** sends `DELETE /monitors/{monitorId}` after confirming a process stop.
A completed process keeps its actual exit result. Dex never signals a process
whose state is unknown.

## Transcript subscriptions and history

The HTTP contract is [`api/openapi.yaml`](../../api/openapi.yaml): schemas
`Item` and `SessionEvent`.

- The [Go projection](../../internal/engine/view.go) renders immutable native
  conversation revisions. Each revision includes entries, the live partial,
  tool state, retry state, and the full native Inbox. The renderer also serves history.
- A first snapshot holds the last 20 turns of the active context. A turn
  starts at an input or a context boundary, and its tool steps count once
  because they fold into one row. When those turns hold more than 300 entries,
  the window starts at the history boundary before the last 300 entries.
  `historyBefore` points at the first entry of the window, and older entries
  load as history. The window start stays fixed for one subscription.
- Snapshots, events, and history pages leave out a done tool output or a
  committed thought longer than 2 KiB and set `truncated`. A thought keeps its
  first line. Failed calls and Dex calls that supply cards keep their output
  so the Web client can show it without a click. These calls are
  `session_new`, `session_fork`, `session_send`, `task_new`, `task_update`,
  `artifact_publish`, and `notify_user` with an Artifact. CodeMode supports a
  single direct return such as `return await tools.task_new({title: "Review"})`.
  General scripts have no reliable link between a call and the returned data.
  `GET .../sessions/{sessionId}/items/{itemId}?entry=`
  returns the full item when the user opens the step.
- An edit preview uses separate unified diff hunks for distant changes. The
  preview limit is 32 KiB across all hunks. When the patch exceeds the limit,
  history shows the omission notice and excludes the replacement arguments.
  The conversation keeps the original tool call.
- A text-only increase sends `append`. Other item changes send `item`.
  Removal, reordering, a committed partial ID change, or a new history boundary
  sends a replacement `snapshot`. Running, foreground task target, and retry
  changes send `run`. A reconnect receives the current target in the snapshot.
- Each subscriber has its own native watch. Snapshot capture and subscription
  share one revision. A reconnect needs no replay. Closing one browser tab
  cannot stop another tab's subscription.
- Queued user input comes from the native Inbox. Withdrawal writes passive
  `dex.withdrawn` entries that display the input and an aborted error. Origin,
  attachments, and task labels come from durable metadata. The live hub has no
  queued or failed input overlay and makes no label lookups.
- A slow subscriber can buffer at most 256 frontend events. Overflow stops
  the watch so the browser can reconnect. Execution never waits for that reader.
  SSE sends a comment line every 15 s.
- `live.Hub.Changed` only helps a stream attach when an empty business session
  receives its first execution reference. The hub encodes typed engine events
  as JSON at the SSE boundary.

`POST /api/bots/{botId}/sessions/{id}/messages/{messageId}/withdraw` removes one
queued input. Under the Session delivery gate, `Bots.Withdraw` calls PiG's
`Submission.Abort`. PiG decides: `aborted` means the input never runs, and
`already_placed` means it runs, so dex answers 409. The control receipt settles
as `unanswered` with reason `withdrawn` and keeps its request ID and source
key, so a channel redelivery does not run it. It sets `delivered_at`, so the
reply outbox sends nothing. A repeated call returns the same message. The
withdrawal writes no `dex.withdrawn` entry, so Edit leaves no stale bubble.

`Bots.StopTask` aborts only the named foreground native task and leaves queued
input; `Bots.StopSession` cancels the session and withdraws its queued input.
After `StopTask` aborts the task, any queued native `followUp` or `steer` items
need a `SubmissionTypeContinue` boundary to run. If loading the Session's
dependencies fails, `StopTask` returns an error after the abort already
succeeded and submits no boundary. In the session layer, `applyMainStop` then
does not call `FinishMainTurnStop`, so the `main_turn_stops` record and the
queued inputs stay pending for retry. Retries submit `SubmissionTypeContinue`
with the stable `stopResumePrefix` request ID so they do not duplicate the
continuation. If dependencies stay unavailable, queued work remains pending
and does not keep executing.

`POST /api/bots/{botId}/sessions/{id}/clear` uses the Session delivery gate and a SQLite writer
transaction to check pending input and insert `context_reset` together. The
engine also checks its active run and native Inbox. A refused request stores no reset.
`Bots.Reset` submits a passive `pi.reset` entry with a stable request ID and
`head: self`. A retry adds no second reset. A handoff is stored in the receipt
content and becomes the reset entry's user message. It does not start a run;
the next run reads it. Reset entries keep their time in
data. Memory files remain available. A follow-up waits for a later run.
PiG uses `QueueAll`: one answer can cover multiple queued inputs. See
[reply routing](sessions.md#input-and-replies).

The composer runs `/clear [handoff]` (alias `/new`) and `/compact [what to keep]`.
A draft that starts with `/` is never sent as a message. The server alone
decides whether work is active. A refused `/clear` shows a warning and keeps the
same request ID for a retry with the same handoff. The menu greys out `/clear`
and `/compact` when the last non-compaction item is a plain reset or is absent.

For native models, a bot can set a context window or inherit the global value.
Clearing the bot value restores inheritance, including later global changes.
With neither value set, PiG uses the model window. A configured window can
reduce a known model window, but cannot increase it. The model's declared
maximum output stays the same. For each API request, PiG can lower the output
budget to fit the estimated input and a safety margin in the effective window.
PiG reserves room for the answer and can start background compaction before it
needs to block a request. Both thresholds require older
history that PiG can compact. The window is not a hard limit on a single input.
An OAR CLI manages its own context; neither Dex setting controls it.

Manual and automatic compaction keep recent context and use a local summary.
The summary contains selected older user and assistant text and native entry
IDs. Its limit is 4 KiB, including up to 1 KiB of manual instructions. It omits
thinking, tool output, and attachments. History entries remain readable.
A manual request ID binds the Session and instructions. Control records that
binding before the call. Native commits its own receipt in the same transaction
as the compaction job: a `dex.compact.receipt` document in session document
scope. Its key uses `scopedDocumentKey`, `<byte length of Bot ID>:<Bot ID><request ID>`,
so different Bots can use the same request ID in the shared store. A retry
returns the existing task only when both conversation ID and instructions
match; otherwise it fails.

`Bots.Compact` starts a native manual compaction. It also runs during a run;
the summary then waits in the native Inbox for the run's next boundary. A conversation
abort withdraws queued summaries. Main Stop aborts only the targeted run. It
keeps the native Inbox and takes the next boundary if input waits.
The view shows a `pending` compaction boundary for each live compaction and a
`queued` one for each summary in the native Inbox. A goroutine waits for the task, and
then for the queued summary. When no summary is placed, it writes a
`dex.compaction` note entry with the outcome `nothing` or `failed`. A summary
that Stop drops, or that a reset makes stale, counts as failed. A restart
before the goroutine ends loses the note, not the compaction.

`Session.Fork` starts a new Session from a writable session. `Bots.Fork` checks that
the entry is visible from the source with `Session.Entries`, then calls
`Session.Fork`. Without `before`, the entry must be an answer without tool
calls, because a copied call would never get its result. With `before`, the
copy ends at the previous visible entry; when there is none, the fork has no
native conversation yet. The control row stores `forked_from` and copies the
model, thinking level and working directory, so `EnsureEmptySession` never reuses a fork and
`ListSessions` lists it before its first message. A fork copies committed entries
only, so a running source gives no live run, queue or failure. The native fork
keeps the source configuration until the next admission. A client UUID reuses
the committed fork when source, boundary, and Runner match. A mismatch returns
`409`. A concurrent retry or failed control write can leave an unreferenced
native conversation. A fork copies history, not files. The Web edit action
copies text into the new composer without attachments.

A snapshot contains only the active native context. Reset and summary entries
show dividers. A reset divider shows its handoff; a summary divider can expand
the summary. `historyBefore` points
to the head entry. The browser requests
`GET /api/bots/{botId}/sessions/{id}/history?before=<entry ID>&limit=100` on demand. The engine
reads `Session.Entries` before that exclusive cursor and returns items
in entry order with `nextBefore`. A page can extend to the previous assistant
or input so a tool call keeps its result. Committed assistant block IDs use
`e<entry ID>:<block index>`. User IDs remain submission IDs; tool IDs remain
call IDs. The browser merges overlaps by ID and keeps queued input last.
Older withdrawn input loads from the same durable entries through history.
