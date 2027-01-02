# Identity

Dex separates four identities that code used to mix. Each identity has one
authoritative source and one resolver boundary. This document describes the
identity layers, the resolver entry points, and the isolation rules that use
them.

## Identity layers

| Layer                      | Value                                            | Authoritative source                                                                                                            | Role                                                                                                  | Boundary                                                                                            |
| -------------------------- | ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| Project ID                 | `projects.id`                                    | `projects.id`, `sessions.project_id`                                                                                            | Groups work and gives a Project context                                                               | Not a Bot, filesystem path, or Runner                                                               |
| Business Bot               | `bots.id`                                        | `bots.id`, `sessions.bot_id`, `tasks.assignee_bot_id`, `tasks.owner_bot_id`                                                     | The Bot that does the work                                                                            | Public Session owner after conversion is `coordinator`; the original Bot ID is deleted              |
| Runtime Key                | Engine resource key                              | `conversation_owners`, `conversation_profiles`, `project_runtimes`, `project_storage`, `session_storage` resolved by the engine | Keys engine resources, locks, grants, Runner environments, DexOAR handles, and active execution state | Not a public Bot ID and not a directory name                                                        |
| Historical Storage Profile | `execution_profiles.id` or a surviving `bots.id` | `execution_profiles`, `project_storage.storage_key`, `session_storage.storage_key`, `conversation_profiles.storage_key`         | Selects `agents/<profile>/`, memory, CLI directories, and profile grants                              | Never returned as a public Bot ID; only listed through `active_profiles` for a Project that owns it |

A Project is a context, not an actor. A Business Bot is an executor, not a
Project. A Task defines an outcome and acceptance. A Session records one work
process. A live view can show several of these values together, but each value
must keep its own source.

## Resolver boundaries

### Task ownership and acceptance

`task.ResolveOwnership` owns Task identity. `task.Ownership` contains three
fields: `ProjectID`, `OwnerBotID`, and `ExecutorBotID`. `task.OwnershipOf`
reads the row without replaying another policy.

- A Project Task has a non-empty `project_id`. Its `OwnerBotID` is always
  `coordinator`. Its acceptance subject is the Project's verified Main Session
  for that exact `project_id`, not the shared Coordinator Bot Main.
- A standalone Task has no Project. Its `OwnerBotID` is the pinned
  `tasks.owner_bot_id`. Legacy rows with no pinned owner fall back to
  `tasks.assignee_bot_id`. The fallback is read compatibility only. It does not
  authorize a new owner after reassignment.
- Reassignment changes `assignee_bot_id`, the delivery generation, and the
  responsible Session. It never changes the Task Owner.
- `task.OwnerMain` resolves the acceptance subject with `TaskOwnerMain` from
  `main_sessions`. The query requires both the Owner Bot ID and the exact
  `project_id` (or `NULL` for a standalone Task). A missing Main is an error.
- A legacy unpinned standalone Task can initialize its Executor Main only when
  no Main exists and no Task pins that Bot as owner. After a Task pins its
  owner or a Project Main becomes required, a missing Main fails closed.

Acceptance and delivery use separate checks:

- The manager role for steering, answering Task questions, linking plugin
  objects, and changing workdir (`CanAct` / `WorkdirAccess`) is available to the
  Owner through a user input and to the Task Owner Main through `user`, `wake`,
  or `child` input. The manager must be a top-level Main Session, must not be
  inside an active delivery, must match the Task Project, must match
  `OwnerBotID`, and must be the exact verified `main_sessions` row. Automation
  input does not grant `RoleManager` in `CanAct` or `WorkdirAccess`.
- Closing a Task (`StatusDone`) checks `actor.manages` (for Bots) or Owner HTTP
  `user` input, preserving the existing contract where the verified Task Owner
  Main may close its own Task during an Automation turn bound to that Main
  (`TestUserTaskOwnerCanCloseOnAutomationTurn`). Wrong-Project Main Sessions,
  executors, child Sessions, and other Bots remain rejected.
- The delivery role is available only to the responsible Session of the
  current generation. The Session must be the Assignee Bot's delivery Session
  in the same Project and must hold a live pending input bound to that Task
  generation. A child Session, an ordinary fork, a retired generation, a
  cross-Project input, and an unrelated Bot fail closed.
- Only the responsible Session can submit `in_review`. Only the Owner or Task
  Owner Main can set `done`. Cancellation keeps the existing write contract
  where an authenticated Session in the same Project (including a delivery
  Session canceling its own Task) or the Owner may cancel an open Task
  (`TestUserTaskDeliverySessionCanCancelItsOwnTask`). A manager cannot combine
  reassignment with a review or closeout decision.
- Workdir updates require an Owner, the Task Owner Main, or the current bound
  responsible delivery Session. The active responsible Session must match
  `project_id` and `assignee_bot_id`. Live decisions, workers, queued input,
  processes, or pending tree work reject the change.

### Session attribution

`session.ResolveAttribution` resolves one Session.
`session.ResolveAttributions` batch-resolves a list.
`session.ResolveAttributionsIn` resolves against a caller transaction. The
resolver reads Session nodes and Task links in two bounded queries. It does not
walk per Session in Go.

`session.Attribution` reports the validated root and execution identity:

- `RootKind` is `task`, `project`, `bot`, or `conflict`.
- `RootSessionID` is the top-level Session in the validated `parent_id` chain.
- `EffectiveParentID` is the validated direct parent ID, or zero when the
  parent is missing or conflicting.
- `ProjectID` and `ExecutorBotID` always describe the requested Session itself.
- `OwnerBotID` is derived from `task.ResolveOwnership` for a Task root,
  `coordinator` for a Project root, and the root Bot ID for a standalone Bot
  root.
- `IsProjectMain` is true only for a verified `main_sessions` row with
  `bot_id = 'coordinator'`, a matching Project, and
  `channel_key = 'project:<project_id>'`.
- `ActiveDelivery` is true only when an active Task link (`in_progress` or
  `in_review`) is on the responsible Session or a managed fork input for the
  current generation.

Task link priority is explicit:

1. `tasks.responsible_session_id` (priority 0).
2. Managed fork input for the current generation: a submission with
   `session_sender_id IS NOT NULL` and a `task_inputs` row matching the Task
   generation (priority 1).
3. Historical `task_sessions` link (priority 2).
4. Managed fork history with `session_sender_id IS NOT NULL` (priority 3).

A direct Session and its ancestors must refer to one Task. Two active Tasks on
one Session conflict. Any direct or ancestor conflict makes the whole result
`RootConflict`. The resolver sets `Conflict = true`, `ConflictReason`,
`EffectiveParentID = 0`, and empty Task fields. Project ID and Executor Bot ID
stay present for diagnostics, but they grant no Task authority.

The resolver checks these conflicts:

| Reason                      | Condition                                                                 |
| --------------------------- | ------------------------------------------------------------------------- |
| `missing_parent`            | A `parent_id` does not resolve to a Session                               |
| `parent_cycle`              | A parent chain repeats a Session                                          |
| `cross_project_parent`      | A parent has a different `project_id`                                     |
| `cross_project_task_link`   | A Task link points to a Task in another Project                           |
| `responsible_bot_mismatch`  | A responsible delivery Session has a different Bot from the Task assignee |
| `multiple_active_tasks`     | One Session has two active Tasks                                          |
| `conflicting_ancestor_task` | A descendant and an ancestor link different Tasks                         |

A managed fork keeps its Task history after its generation is retired. Its
current delivery authority exists only while a bound input matches the current
generation. An ordinary `forked_from` fork is not a Task link and inherits no
Task authority or Task attribution. Direct `parent_id` children inherit the
root task group through the validated chain.

### Engine execution identity

`engine.resolveBusinessIdentity` resolves a public business `Ref`
(`{BotID, conversation ID}`). It validates the direct `conversation_owners`
row, resolves the runtime key, and resolves the physical storage profile.
Mismatched business refs return `ErrNotFound`.

`engine.resolveProfileIdentity` resolves an internal extension or CLI profile
`Ref`. It validates the conversation owner, resolves the runtime key and
profile, and requires the profile to equal the supplied profile ID. Internal
callbacks can carry a profile Ref; they never become public Session owners.

Resource lookup uses the runtime key. File directories, Runner workspaces,
memory, CLI session directories, and profile grants use the resolved storage
profile. The same split applies to:

- `DexOAR` handles (`RunDexOAR`, `CompactDexOAR`, `SteerDexOARInput`,
  `StopDexOARTask`, `InspectDexOAR`). Pool identity carries the business
  `ownerRef`, `runtimeKey`, and `profileBotID`.
- CLI launch and dispatch (`PinCLITurn`, `RunnerOffline`, provider checks, and
  reconnect checks). CLI bindings keep the profile and Session; the runtime key
  keys engine resources and locks.
- Tool workspaces (`toolWorkspaceIdentity`, `withRunner`). The runtime key
  opens the Runner lease; the profile selects the physical Bot workspace.
- Context inspection and session environment. Cache keys use the runtime key;
  displayed and persisted execution identity keeps the business owner.
- Compaction receipts. `compactOnce` uses the resolved storage namespace with a
  length-prefixed request key in session document scope. A receipt cannot be
  replayed under another Bot or Project namespace. Manual compaction keeps the
  same conversation and thread; it does not open a second thread.

## Identity source matrix

| Area                             | Authoritative source                                                                                                                                                                                   | Unified resolver and entry points                                                                                                                                                                                                                                   | Main callers                                                                                                                                        |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| Task ACL, delivery, and workdir  | `tasks.project_id`, `tasks.owner_bot_id`, `tasks.assignee_bot_id`, `tasks.generation`, `tasks.responsible_session_id`, `tasks.runner_id`, `tasks.cwd`; `main_sessions`; `task_inputs`; `task_sessions` | `task.ResolveOwnership`, `task.OwnershipOf`, `task.OwnerMain`, `task.CanAct`, `task.Actor`, `task.ActiveDeliveryTask`, `task.ActiveTaskInput`, `TaskForScopedReceipt`, `TaskForInput`, `SessionDeliveryTask`, `Ledger.SetWorkdir`                                   | Task tools, HTTP Task API, Task wake scheduler, Board/Work reads, Session admission, Task workdir checks                                            |
| Session attribution              | `sessions.id`, `parent_id`, `project_id`, `bot_id`, `channel_key`, `forked_from`; `tasks`; `task_inputs`; `submissions.session_sender_id`; `task_sessions`; `main_sessions`                            | `session.ResolveAttribution(s)`, `session.ResolveAttributionsIn`, `session.Attribution`, `session.RootKind`; SQL `ListSessionAttributionNodes` and `ListSessionAttributionTasks`                                                                                    | Session list/detail, Board and Work projections, question and control-target checks, Artifact descendants                                           |
| Outbox and notifications         | `outbox_messages.session_id`, `outbox_messages.bot_id`, `outbox_messages.channel_id`, `outbox_files`; `sessions.bot_id` and `session_storage.storage_key`; `submissions.origin` and `channel_context`  | `session.notifySource`, `session.CheckWorkWrite`, `notify.EnqueueInTx`, `session.UploadStorage` where file scope is needed                                                                                                                                          | Session settlement, `notify_user`, question answers, channel delivery, conversion confirmation                                                      |
| Session tools and controls       | `sessions.id`, `project_id`, `bot_id`, `channel_key`; `submissions`; `task_inputs`                                                                                                                     | `session.ToolSource`, `liveWorkSource`, `CheckToolWrite`, `CheckWorkWrite`, `controlTarget`, `checkRunScope`; Task `CanAct` for active delivery targets                                                                                                             | `session_*`, `monitor_*`, `task_*`, project tools, question answers, CLI bridge tool calls                                                          |
| Engine execution and transcript  | `conversation_owners.conversation_id`, `bot_id`; `conversation_profiles.conversation_id`, `storage_key`, `project_id`; `conversation_profiles` and `project_storage`                                   | `engine.resolveBusinessIdentity`, `engine.resolveProfileIdentity`, `executionKey`, `resolveStorage`, `dexOARPoolIdentity`                                                                                                                                           | Engine open/submit/continue/stop, transcript and context reads, tool execution, Runner leases                                                       |
| DexOAR, CLI, and compaction      | Same execution tables plus `sessions.execution_id`, `exec_record_ids`, `exec_documents`, `cli_bindings`                                                                                                | Same identity resolvers; `PinCLITurn`, `RunnerOffline`, `CompactDexOAR`, `compactOnce`, `scopedDocumentKey`                                                                                                                                                         | Connected CLI turns, OAR CLI providers, manual compact, `session_compact`, stop and steer controls                                                  |
| Project conversion               | `project_conversions`; `execution_profiles`; `project_storage`; `session_storage`; `conversation_profiles`; `project_runtimes`; `converted_tasks`; `conversations`/`sessions`                          | Conversion service and SQL `SessionStorage`, `ConvertedProject`, `ActiveProfileByKey`, `RuntimeStorage`, `BindConversionSessions`, `BindConversionTasks`, `TransferProjectMain`, `TransferProjectTasks`, `RetireConvertedIdentity`; `RefreshConverted` after commit | Project conversion preview/claim/drain/release/recovery, Project Main routing, channel and Event destination checks, task and upload storage lookup |
| Automation                       | `automations.id`, `bot_id`, `project_id`, `target_session_id`; `automation_runs`; `submissions.source = 'automation'`; `operations`                                                                    | `automation.ToolService.toolCaller`, `operation`, `mutate`, `automationRestricted`, `automationVisible`; persisted Session tied to `engine.TaskContext`                                                                                                             | `automation_list`, `automation_get`, `automation_update`, `automation_run`, HTTP Automation API, scheduler, Automation results                      |
| Board and Work read models       | `tasks` and `submissions` projections in `ListWorkTasks`; `ListSessionSummaries`; `ResolveAttributions`; `questions`; `events`                                                                         | `task.ResolveOwnership`; `session.ResolveAttributions`; `boardSnapshot`; `workSnapshot`; `openQuestionNeedKey`; `workSessionTaskLink`; `projectMainQuestions`; `deliveryTasks`                                                                                      | `/api/tasks`, `/api/board/attention`, `/api/work/sessions`, session list/detail, conversion inventory                                               |
| Prompt and memory                | `sessions` and `conversation_owners`; `session_storage.storage_key`; `projects.id`; `execution_profiles`; `bots.instructions`; Memory files under `memory/agents/`                                     | `session.MemoryContext`, `engine.MemoryContext`, `memoryRepo.Extension`, `projectSummaries`, `admissionOptions`, `executionProfile`, `projectContext`, `UploadStorage` for Session file scope                                                                       | Native and CLI prompt sections (`instructions`, `memory`, `agent-memory`, `memory-rules`), memory tools, Project instruction ownership              |
| Event sessions and subscriptions | `event_subscriptions.id`, `bot_id`, `notify_bot_id`, `mode`, `generation`; `event_batches`; `events`; `sessions.channel_key`                                                                           | `session.eventSessionMatches`, `ensureEventSession`, `reportMain`, `checkSortingInput`, `GetEventSessionEventSubscription`                                                                                                                                          | Event intake, sorting batches, reports, Event Session history, converted Event targets                                                              |
| Uploads and attachments          | `<data dir>/agents/<storage-profile>/workspace/uploads`; `sessions.id` and `session_storage.storage_key`; Task entry `attachmentBotId` and upload metadata                                             | `session.UploadStorage`, `upload.New(bot.Home(dataDir, key))`, `resolveAttachments`, `Tasks.Assignee` and entry validation                                                                                                                                          | Message upload, Task Timeline attachment, Session upload read, `task_read` attachment copy, Channel upload handling                                 |

## Actionable rules

### Project and Session scope

- A Project Main Session is selected by `projects.main_session_id` and
  validated by `main_sessions`. The shared `coordinator` Bot ID alone never
  grants Project Main authority.
- A Project boundary follows `project_id`. A Session, child, Task, Automation,
  Event Session, or upload in another Project is not in scope, even when both
  Projects use the same `coordinator` or the same Business Bot.
- A child Session keeps its own `bot_id`. Its Task attribution and Project
  membership come from validated `parent_id` links. A cross-Project child is
  rejected by `controlTarget` and attribution reports `cross_project_parent`.
- Session control targets use `controlTarget`: self, direct same-Project
  children, Main-owned Sessions, and active Task delivery require the exact
  validated identity. A mismatched Project, Bot, parent, or Task generation is
  `ErrNotFound`.
- A Session with an attributed Task must resolve through the current `task_*`
  rules. Historical `task_sessions` rows stay visible as history; they do not
  authorize new delivery.

### Automation tools

`automation.ToolService` resolves the caller from the persisted Session tied
to `engine.TaskContext`, never from a CLI profile path alone. The Automation
visibility rule is:

- If the caller Session has a Project (`conv.ProjectID.Valid`), visibility is
  restricted to Automations with the exact same `automations.project_id`.
- If the caller Session has no Project and runs under a historical delegated
  profile (`conv.BotID != c.BotID`), visibility is restricted to projectless
  Automations (`project_id IS NULL`, `filter = "none"` in `automation_list`).
- If the caller Session has no Project and its Bot equals the tool caller Bot
  (`!conv.ProjectID.Valid && conv.BotID == c.BotID`), the caller is an ordinary
  projectless Bot and keeps its existing unfiltered Bot scope (`filter = ""`).
- `automation_get`, `automation_update`, and `automation_run` compare the raw
  `sqlc.Automation.ProjectID` (preserving SQL `NULL` vs empty string) and return
  `ErrNotFound` before any write when restricted and mismatched. The writer
  transaction rechecks the same scope before mutation and before admitting a
  run.

Automation runs and results stay tied to the persisted owner and Project.
`automations.bot_id` can name a converted storage profile; it must not be
replaced with `coordinator` for display or lookup without the project binding.

### Prompt and memory scope

- `session.MemoryContext` looks up the Session by `execution_id` and current
  business Bot. A missing or mismatched execution owner grants no memory.
- A Project Session uses `agents/project-<project_id>/` for its Project index.
  The `memory` section carries the Project's read-only summaries. The
  `agent-memory` section carries the Project index.
- A converted historical Main Session resolves `PrivateOwner` only when its
  `session_storage.storage_key` maps back to the same `project_id` in
  `project_storage`. Its private profile memory does not become another
  Project's memory.
- A plain Bot Session uses its Bot's `agents/<bot_id>/` memory and the global
  index. Project private memory and Project instructions do not enter it.
- Project instructions come from `projects.instructions`. Conversion copies
  Bot instructions into that field once. `ProjectOwnsInstructions` prevents a
  duplicate historical profile instruction from being appended again.

### Event and upload boundaries

- An Event subscription stores its owning profile in
  `event_subscriptions.bot_id` and its delivery target in
  `notify_bot_id`. The isolated Event Session key includes subscription ID,
  owner profile, and target Bot. `eventSessionMatches` checks the exact key and
  Project binding; a converted target must resolve to the same converted
  Project and storage profile.
- An upload belongs to the storage profile that received it. A converted
  `coordinator` Session resolves the upload directory through
  `session.UploadStorage` and `session_storage`; a path parameter cannot select
  a converted storage key. A Task entry records `attachmentBotId` for the Bot
  that received the upload, so reading or copying the attachment after
  reassignment uses the original namespace.
- Artifacts stay in `<data dir>/artifacts/` and keep their publisher and
  Session references. They do not use a storage profile directory.

## Fail-closed behavior

Missing, stale, or conflicting references never expand authority:

- Attribution conflicts return `RootConflict` with reason codes above. Work
  and Board projections clear `ParentId`, `TaskKey`, and `TaskTitle` instead of
  showing a raw parent or historical Task link. The original execution Bot and
  Project ID remain available for access checks and diagnostics.
- Task ACL returns `task.ErrForbidden` for missing owner, wrong Project, wrong
  Bot, retired generation, non-responsible delivery, child actor, or
  unauthorized steering/workdir input. SQL scope queries return `sql.ErrNoRows`
  for a missing or cross-Project responsible Session or input.
- Engine business and profile checks return `ErrNotFound` for a missing owner
  or profile mismatch. `RunDexOAR`, compaction, CLI pinning, context reads, and
  tool workspaces use the same failure.
- Conversion validates storage, runtime, conversation, Task, and Main bindings
  before it commits or retires the source Bot. A conflicting binding stops the
  transfer and preserves the source identity.
- Automation scope checks return `ErrNotFound` and make no run, submission,
  operation, or Automation state change.
- Upload lookups return `upload.ErrNotFound` or route `404` when the storage
  namespace does not match.

## Removed duplicate decisions

This change removes local policy copies that disagreed under Projects and
conversion:

- Task owner and acceptance subject calculation was repeated in ACL,
  reconcile, Task tools, and Work reads. It now uses `task.ResolveOwnership`,
  `task.OwnershipOf`, and `task.OwnerMain`.
- Session Task labels and parent grouping were derived separately in Session
  list, Session detail, Board, and Work SQL. They now use
  `session.ResolveAttributions` and the validated projections.
- Runtime key and storage profile resolution was repeated in OAR pool lookups,
  compact receipts, CLI launch, context reads, and tool workspaces. It now uses
  `resolveBusinessIdentity`, `resolveProfileIdentity`, `executionKey`,
  `resolveStorage`, and `toolWorkspaceIdentity`.
- Task scope checks in delivery, Task input binding, superseded input cleanup,
  Task questions, and Work task selection now carry the Project and assignee
  constraints in the authoritative queries instead of callers guessing from a
  raw Session or Task ID.
- Automation tools repeated Bot-only comparisons. They now share
  `automationRestricted`, `automationVisible`, and `toolCaller` across all four
  entry points.
- Outbox and Session compact authorization branched between Project and
  non-Project checks. They now share `CheckWorkWrite` and `liveWorkSource`.

## Deliberately retained differences

| Difference                                                               | Why it stays                                                                                                                                                                                                                                                                  |
| ------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Project Main unread `done` state is independent per Project Main Session | `sessions.seen_at` belongs to the Session row. A shared Coordinator Bot Main must not mark another Project Main's result as read.                                                                                                                                             |
| `api.Session.Main` is true only for a Bot Main (`channel_key = 'main'`)  | Existing API and Web contracts use `projects.mainSessionId` for Project Main. Changing this boolean would confuse Bot Main and Project Main callers.                                                                                                                          |
| No default Project Owner rule                                            | Project Tasks use `coordinator` plus the exact Project `main_sessions` row. Standalone Tasks use the pinned `owner_bot_id`, with legacy `assignee_bot_id` read fallback. Dex never infers an owner from a current Bot or Project default.                                     |
| No-Project Session read tools vs Task strict isolation                   | `session_list`, `session_read`, and `session_search` keep cross-Bot discovery for ordinary delegation and history review. `task_*` writes, delivery, acceptance, and Project/Main controls require exact identity and fail closed.                                            |
| Historical automation storage display                                    | Existing `automations.bot_id` values for converted profiles stay as stored. This change enforces Project and Bot visibility but does not rewrite historical Automation ownership or labels. A later UI/Automation task can add the display mapping.                           |
| Managed fork history vs current delivery                                 | A managed fork keeps its Task attribution for history after its generation is retired, but only a current bound input grants delivery authority. An ordinary `forked_from` fork inherits no Task authority or attribution.                                                    |
| Legacy standalone Task fallback                                          | Old rows may have `owner_bot_id` empty. `ResolveOwnership` falls back to `assignee_bot_id` on read. Pinning the owner later fixes it; reassignment does not silently change it.                                                                                               |
| Shared `coordinator` Bot ID across Projects                              | Coordinator remains one Bot for public routing and the shared settings surface. Project Main identity is always the validated `main_sessions` row and `project_id`, never the bare `coordinator` ID.                                                                          |
| Task Owner Main closing a Task on an Automation turn                     | `StatusDone` keeps `actor.manages` while `CanAct` and `WorkdirAccess` keep `isManager` (`user`, `wake`, `child`). Preserves the existing triage Automation close contract (`TestUserTaskOwnerCanCloseOnAutomationTurn`) without granting steering or cross-Project authority. |

## Reusable interfaces and tests

The following interfaces give the next UI and delegation work one identity
source:

- `task.Ownership`, `task.ResolveOwnership`, `task.OwnershipOf`,
  `task.OwnerBotID`, `task.OwnerMain`, `task.Actor`, `task.BotForInput`,
  `task.CanAct`, and `task.TransitionStatus`.
- `session.Attribution`, `session.RootKind`, `session.Service.ResolveAttribution`,
  `session.Service.ResolveAttributions`, and
  `session.ResolveAttributionsIn`.
- Task ownership, delivery, and conflict samples:
  `internal/task/identity_regression_test.go`.
- Session attribution samples:
  `internal/session/attribution_test.go`.
- Real-entry identity matrix samples:
  `internal/app/identity_matrix_test.go`.
- Supporting boundary samples:
  `internal/automation/tools_project_isolation_test.go`,
  `internal/engine/identity_isolation_test.go`, and
  `internal/server/work_attribution_test.go`.

## Related documents

- [Tasks](tasks.md) for the Board workflow, Timeline, and workdir rules.
- [Sessions](sessions.md) for Session trees, Main Sessions, and Runners.
- [Bots](bots.md) for Project settings, Memory, and conversion.
- [Automations](automations.md) for schedules, runs, and results.
- [Architecture](architecture.md) for storage ownership and runtime boundaries.
