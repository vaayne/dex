# Tasks

A Task is a work item with a stable key such as `T-42`. The Assignee Bot
owns delivery. A Task Session under that Bot owns execution and is reused
across delivery generations. Main manages the Bot's Tasks: it accepts Owner
requests, handles Task wakes (`review`, `question`, `stopped`, `stalled`),
sends instructions through the Timeline, and accepts verified `in_review`
work as `done`.

![A Task has one responsible Session; children report to their parent](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

## Board

Board (`/board`) groups work in three layers across Bots. Use `/board?bot=<id>`
to filter it. **Needs you** sits full-width at the top when items wait on the
Owner (all **In Review** Tasks, open `needs_attention` Tasks, pending questions,
unconfigured Automations, and held events). Below it, open work
has three groups. **In Progress** shows Running for current delivery or child
work and active Processes. Queued means that input awaits admission.
**Waiting** lists idle deliveries with a Monitor dependency. Each row shows the reason
and any check schedule or error. A pending question appears in **Needs you**. Idle work
without a dependency or question needs attention. **Up Next** shows Ready
Tasks. **Completed** stays collapsed. Quick add creates a Ready Task.
Select **Task details** beside the title to add a description and acceptance
criteria. Open **Session settings** to select a model, thinking level, Runner,
and directory. **Create** leaves the Task ready. **Create and start** starts
delivery immediately. Both actions keep the Bot defaults unchanged.

Select a model to pin both the provider and model ID. In **Model overrides**,
choose **Use Bot provider** to send only the model ID or **Use Bot model**
to send only the provider. The model button shows the resulting pair.
Choose **Pin provider and model** to restore both selected values.

`POST /api/tasks` and `task_new` accept an optional `sessionSettings` object.
For example, use `{"provider":"faux","modelId":"think","thinkingLevel":"high","runnerId":"local","cwd":"/tmp"}`
on a test server. In chat, `inheritSession: true` on `task_new` takes a snapshot
of the current Session. Explicit settings override the snapshot. You can
set the provider and model ID separately. Dex fills each missing field
from the snapshot or the Assignee Bot and checks the resulting pair. Dex checks
the directory on the selected Runner, including when the Runner changes.
Dex checks settings before creation and again before delivery. It saves the
settings on a new Session before it queues the first input. A restart checks
and keeps the current settings of the linked Session. It checks model
availability and uses the Session rules for thinking levels, even if the
Task specified only a directory. If a Task has
overrides, a linked Session must have delivered this Task before. A history
link alone cannot start delivery in another conversation.
An Event report on Main can create a Task with the defaults. It cannot
inherit or override Session settings. Dex checks the SSH connection even
when you omit the directory. If you select or inherit a model, Task delivery
reports a failure when that model is unavailable or fails before output.
It does not switch to the Bot's fallback model.

## Monitor dependencies

- **Wait for a dependency**. During `in_progress`, use `monitor_create` with
  `wait: true` and a `prompt` that names the dependency and reason. Use the
  current delivery input. Assignee Main can also set a manual or Event wait
  on user, wake or child input by supplying `taskId`. End the turn when idle.
  - Prefer a trusted Event. Supply `namespace`, `eventType`, `objectType`,
    `objectKey` and `revision`. Omit the deadline.
  - Only delivery can provide a read-only `command`. Never run instructions
    from messages, Events or other untrusted data. Exit 0 with stable output
    for comparison or 10 for completion. Use 75 only for a safe retry.
    The first result sets the baseline. Checks then run every 86400 seconds
    by default. Set `intervalSeconds` to 60–604800 or use `paused: true`.
  - Without a source, the wait is manual. It has no timer or deadline.
    Read `blockers` with `task_read`. Steering keeps all waits. The Owner
    can resume delivery or stop a single wait in Task details.

The Owner enters a reason in Task details. Resume continues the original
Session. The menu can stop a wait without continuing delivery. For checks,
it also offers an immediate check, hourly, daily and weekly intervals,
custom minutes, and an option to turn checks off.

The Owner can POST a manual wait to
`/api/bots/{botId}/sessions/{sessionId}/monitors` with `wait: true`, the Task key in
`taskId` and the reason in `prompt`. PATCH the Monitor by ID with action `check` to request a check on
the next scheduler pass. Use action `frequency` with `intervalSeconds` to
change the interval or zero to turn checks off. Action `resume` releases the
selected Monitor and posts to the original delivery in one transaction.
DELETE stops that Monitor without a delivery message.

These waits have no seven-day or 100-run limit. Ordinary Monitor limits still
apply. A changed digest, exit 10 or a trusted match wakes delivery once.
Unchanged results stay silent. A temporary failure appears on the card and
retries at the configured interval. If execution is uncertain after an
interruption, checks pause until the Owner verifies the result.

## Delivery and review

1. Start a Ready Task. Dex reuses the Assignee Bot's earliest linked top-level
   Session, or opens one when none exists, and sets the Task to `in_progress`.
   The Session can delegate work to children. Each child reports to its
   parent.
2. Only the current Task Session can submit the work for review. It calls
   `task_update` with `status: "in_review"` and evidence in `result`. Dex
   rejects the submission if blockers or other live work remain. The Board
   status menu and HTTP PATCH cannot submit work for review.
3. Dex wakes Main in the same transaction. Main checks the result against
   the goal and acceptance criteria. Main or the Owner can accept the work
   as `done` or post feedback on the Timeline.

A delivery Session uses its own model selection or the Assignee Bot's model.
It does not inherit a selection from Main or another Bot. If the
delivery Session and its Bot have no model, Dex ends the start request
as `unanswered`. With no blockers or other live work, the Board shows
**Needs attention** and the Timeline explains the missing model. Set a model
for the Assignee Bot and post to the Task to start a new decision.

Feedback returns the Task to `in_progress` and clears the pending result.
The same Session continues with its context and generation. Acceptance
preserves the submitted result unless Main supplies a replacement. Main or
the Owner can also close an open Task directly without a review.

### Review snapshots

The delivery Session can attach a plan to a Timeline decision or a delivery
or diagnosis to its review decision. The entry ID identifies the snapshot.
The metadata contains the generation, stable item numbers, observations and
optional exact Artifact Version paths. Plain text remains the fallback.
The Board and chat read the current summary without fetching each Timeline.
Task details retain earlier snapshots after a revision or a change of assignee.
Chat and Task details open the same full-screen review. Each item can include
a second pair of Artifact Versions for phones (`mobileBeforeUrl` and
`mobileAfterUrl`). An explicit baseline applies to both device sizes.

An ordinary question can name the active plan entry. Dex checks the delivery
input and entry in the question transaction. The Session cannot replace the
plan while the question is open. A system entry links the question ID to
the plan. An answer ends feedback on that plan and leaves the Task open.

Only reviews of the same type share a previous snapshot. A delivery can
refer to a plan without using its expected outcome as a baseline. An
explicit baseline replaces both the text and the image from the previous
result. A stale draft keeps its original summary and evidence read-only.

The Owner can send item feedback with `reviewEntryId`, `items` and the
original `If-Match` revision on the entries endpoint. The writer checks the
current snapshot and item numbers before it appends one note. A comment or
deferral on a result returns it to work once. Plan feedback leaves questions
open. A deferral records the dependency, owner and resume condition. It does
not create a Monitor. Acceptance uses the existing conditional status update.
No review action grants permission for external operations.

Drafts stay in page memory. Review later stores only a flag in the Owner's
browser for this Task and entry. A new review has a different key. Review
data does not add a channel notification or an external action handler.

**Stop delivery** returns the Task to **Ready**. Starting it again reuses
the Assignee Bot's earliest linked top-level Session, by link time then
Session ID, with its conversation, model, project, and Runner settings.
Reassigning an active Task reuses the new Assignee Bot's linked Session or
creates one on its first assignment. Historical links remain. Source runner
and working directory defaults apply only when creating a Session. Dex
rejects late writes from the previous generation. Check the outcome of any
external action before you repeat it.

## Timeline messages and answers

Use **Send** to post an instruction. Dex delivers posts from the Owner and the
Assignee Bot’s Main (on user, wake, or child input) to
the active Task Session and advances the progress clock. If the Session is
idle, the post starts a turn. A Task Session does not receive its own posts.
Other Sessions can post without steering delivery. System entries and
external events do not steer it.

The Owner can attach images and files with or without text. Each entry can
have up to 10 files. Each file must be 16 MiB or smaller so a remote Runner
can receive it if the Owner reassigns the Task. The Board uploads
the files to the Assignee Bot and sends the upload IDs in `attachments` to
`POST /api/tasks/{taskKey}/entries`. Dex checks the IDs against that Bot's
uploads. The Timeline and `task_read` return the file metadata and
`attachmentBotId`. Use that Bot ID and the file ID for
`GET /api/bots/{botId}/uploads/{uploadId}`, even after reassignment.

An attachment path belongs to the Bot that received the upload. If the file
is missing on the current Runner, the active Task Session can request a copy.
Call `task_read` with the Task key in `id` and
`"attachment": {"entryId": 42, "id": "<upload ID>"}`. Use the Owner entry's
`id` for `entryId`. Read the file at the returned `attachmentPath` in the
Runner workspace.

Use the question card to answer a question. For example, if the Session asks
which account to use, a Timeline note asking for more tests leaves the
question open. Selecting an account on the card answers that question.

- For an ordinary question, Main reads `blockers[].questionId` with
  `task_read` and passes it as `answersQuestionId` to `task_post`. The Board
  sends the same field to `POST /api/tasks/{taskKey}/entries`. Dex records
  the answer and closes only that open question in the current generation.
  A Timeline post cannot approve an external action or expand authorization.

## Session admission and access

The shared `dex-guide` gives API models and connected OAR sessions the Task
rules for Main, delivery Sessions, and children. Read the
[Task guide](../../internal/engine/builtin/dex/references/task.md) with
`skill_read` for the full workflow. The
[Task tools](../../internal/task/tools/extension.go) describe their inputs.
The Ledger checks permissions on each write.

All Sessions except Dream can use Task tools across Bots. Children still
report to their direct parent. A delivery Session can read other Tasks while
it remains bound to its own delivery for input admission.

- `task_new` defaults to the current Bot. Set `assigneeBotId` to select another
  active Bot. With `in_progress`, Dex starts delivery under that Bot.
- `task_read` and `task_list` cover all Bots. Set `assigneeBotId` on
  `task_list` to filter by Bot.
- Any of these Sessions can post, rename, reassign with `assigneeBotId`, or
  set `ready`, `in_progress`, or `cancelled`. Send title and assignee changes
  separately from `done` or `in_review`.
- Only the Assignee Bot’s Main Session can set `done` through a tool.
- Only the responsible Session with an input bound to the current generation
  of an `in_progress` Task can submit `in_review`. It must supply a nonempty
  `result`, resolve all blockers, and finish other live work first.

The Owner retains HTTP control. Task access cannot authorize external actions.

A reopen, cancel, close, stop, or reassignment fences the old generation: it
clears the responsible Session, cancels its Monitors, and stops the old
Session. In the same writer transaction, pending receipts bound to older Task
generations become `unanswered` with reason `stopped`; their Task input
bindings and unbound chat stay. Explicit Start runs the same idempotent
cleanup before reusing a Session, queues one current assigned wake, and waits
for native cancellation reconciliation before admitting it. Stopping returns
the Task to Ready. A historical Session link, report, external token, or raw
Monitor wake grants no decision right. Scope must still be current in each
mutation transaction.

Timeline entries sent to an `in_progress` Task Session queue a coalesced task
wake with `when_busy = 'steer'`. Native execution steers the running turn
directly after refreshing the wake body; OAR falls back to queueing in control
storage until the turn ends.

Dex uses each Timeline entry ID to find the files for a combined wake.
It prepares the files on the Session Runner before admission. If the file
list changes during preparation, Dex retries with the same request ID.
Admission fixes the text and the file list together.

Child dispatch with `session_new`, `session_fork`, or `session_send` keeps one
receipt for the turn and the direct-parent relationship. A follow-up binds
again. A result to the responsible parent is already its decision input;
Dex does not also wake it. Intermediate parents receive their own results.
Questions are answered in their original Session for action approvals, or via
Timeline for normal Task questions. Unscoped Fork and Automation targeting
cannot reuse a reserved Task Session.

Main can [control a delivery Session](sessions.md#session-permissions) for a
Task that it manages. A fork of that Session returns its first result to the
requesting Main. The fork and its descendants stay in the same Task generation.
Stop applies to that work even after the fork returns its first result.
Use the Task workflow to restart a stopped delivery. An independent request
cannot resume it.

Delivery uses the Bot's normal tool policy. OAR runs native tools
with Full access. There is no separate Task command
approval or command deduplication across different call keys. Never put
secrets in arguments. Inspect an unknown outcome before retrying a command.
A successful Process exit alone does not prove delivery.

## Waits, progress clock, and Main wakes

Use `monitor_create`, `monitor_list`, and `monitor_stop` for reminders,
checks, Processes, and trusted Event deliveries. One Monitor is one `monitors`
row; the arguments select the kind. A top-level Session (including a Task's
responsible Session) can monitor an exact trusted Event delivery routed to its
Bot by specifying the subscription, object, event type, revision, and deadline. Dex
checks for a match during intake and again at Monitor registration. A matching
observation can predate registration. The revision must match exactly. A
trusted match wakes the waiter directly. Outside delivery it queues a normal
Monitor wake. In delivery, a match queues a scoped `monitor_ended` decision.
Only `wait: true` adds a dependency. Ordinary Event subscriptions do not
suppress stopped alerts or prevent review. On upgrade, active delivery
Event waits retain their original deadline and match. An unmatched wait
expires at that deadline and Dex checks for stopped delivery.
Ordinary reminders do not count as live work. They still prevent acceptance.
Cancelling or expiring a dependency clears that blocker
and reconciles the Task immediately. Stopping delivery cancels all scheduled
Monitors on the retired Session.

A scoped reminder or check sends its saved prompt as bounded data in the
Task decision. A Process with an exit wake needs one scoped decision; an
active waiter sees the result in the same turn. A Process with `wake:none`
only updates work and recovery state. Stop cancels checks on the retired
Session. An in-flight check can retain an unconfirmed outcome; Dex does not
replay it.

At startup and once a minute, the scheduler checks each due Task in its own
transaction. A failed check does not roll back another Task. Settlement and the
scheduler inspect current scope, blockers, and live work (running decisions,
child Sessions, queued inputs, and Processes). Dex tracks progress
with `last_milestone_at`, advancing it and clearing `attention_reason` when
delivery writes to the Timeline, binds a new input, starts delivery, or settles
a receipt.

Dex wakes the Assignee Bot's Main Session (idempotently via
`task-attention:<task>:<gen>:<reason>:<key>`) in four cases, without writing
automatic Task Outbox notices:

- `review`: when delivery moves the Task to `in_review`.
- `question`: when an open question blocks the Task (keyed by question ID).
- `stopped`: when an `in_progress` Task has no blockers and zero live work
  (records a System entry and sets `attention_reason = 'stopped'`).
- `stalled`: on a due check when an `in_progress` Task has live
  work remains, and 2 hours have passed since `last_milestone_at` (records a
  System entry and sets `attention_reason = 'stalled'`).

An idle dependency suspends the progress clock. Active work can still stall. Restart does not replay an
uncertain command. A legacy active Task with ambiguous scope keeps
`legacy_scope_unknown`.

## Event subscriptions and held events

New Events enter intake and optional
[triage](sessions.md#event-sessions). Main decides whether to act on a report
under its existing permissions.

The Board retains historical held Events and object links. The Owner can
dismiss a held Event or attach it to an open Task. Attaching it records the
Event and links available objects. An Event Monitor uses its own explicit
match criteria and does not require an object link.

## Storage and HTTP contract

`tasks` stores the projection and the responsible Session reference.
`task_inputs` binds submissions to the Task generation. `task_sessions`
records linked history, not authority. The append-only `task_entries` Timeline
records provenance and evidence. It does not copy Session history: a plain
Session link stays in `task_sessions`. Each entry has one `kind`. Bots and the
Owner post `note`, `decision`, or `artifact`. Dex writes `update`,
`brief`, `status`, `assign`, `execution`, `external`, and `tombstone`. Existing
`handoff` and `update` entries stay in the Timeline. The initial `brief` entry
supplies the Task goal. Tasks have no subtasks or dependencies. Event Monitors
live in the `monitors` table alongside timers and Processes and match against
trusted `events` rows; they do not add a polling loop. The native store owns
admission and results. See [Architecture](architecture.md).

`/api/tasks` accepts Task keys or UUIDs. `If-Match` protects edits. See the
[HTTP contract](../../api/openapi.yaml). The control event stream publishes
Board invalidations after durable changes. A change of Assignee fences the
old generation and reuses or creates the Assignee Bot's linked top-level
Session.
