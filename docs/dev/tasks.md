# Tasks

A Task is a work item with a stable key such as `T-42`. The Assignee Bot
owns delivery. A dedicated Task Session under that Bot owns execution. Main
manages the Bot's Tasks: it accepts Owner requests, handles Task wakes
(`review`, `question`, `stopped`, `stalled`), sends instructions through the
Timeline, and accepts verified `in_review` work as `done`.

![A Task has one responsible Session; children report to their parent](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

## Board and lifecycle

Board (`/board`) groups work in three layers across Bots. Use `/board?bot=<id>`
to filter it. **Needs you** sits full-width at the top when items wait on the
Owner (all **In Review** Tasks, open `needs_attention` Tasks, pending questions,
CLI prompts, unconfigured Automations, and held events). Below it, open work
uses up to two columns: **In Progress** for active delivery and **Up Next** for
**Ready** Tasks. Blocked Tasks stay at the top of their own column instead of a
separate strip. **Completed** stays collapsed at the bottom. Quick add creates
a Ready Task without starting a Session. Ready stays idle. Creating a Task in
progress or moving it to **In Progress** starts delivery. The Task stores the
goal and acceptance criteria. The initial decision and binding commit together.

The Board displays four user-facing states mapped from the stored `workState`
values: **In progress** (`working`, `deciding`, `queued`), **Blocked**
(`needs_input` with question text, `waiting` with active Monitor), **In review**
(`review`), and **Needs attention** (`needs_attention`).

Open a Task to see its Timeline, evidence, linked Sessions, blockers, and
delivery result. The Timeline shows entries newest-first with the Composer
pinned directly above it. The Composer has a single **Send** button that posts
a Timeline entry (`POST /api/tasks/{taskKey}/entries`). Every Owner or Main
writable entry (`note`, `decision`, `handoff`, `update`, `artifact`) steers the
active Task Session without restarting it, consumes open non-action questions
of the current generation, and advances the progress clock. If the Task is
**In Review** with a responsible Session, posting a Manager entry returns it to
**In Progress** on the same Session and generation (without fencing) and clears
`acceptance_result`. System, External, and bookkeeping entries do not steer.

**Stop delivery** fences old Session inputs, approvals, Monitors, and external
claims before it signals cancellation, and returns the Task to **Ready**.
Starting delivery creates a new Session. Reassignment also fences the old
generation. Neither transfers questions, credentials, or control of an old
Session. Old Session IDs stay reserved. An unresolved external effect remains
evidence to inspect, not permission to retry it.

When delivery is verified, the Task Session submits its result with
`task_update` and sets the status to **In Review**. Dex wakes Main in the same
transaction. Main or the Owner accepts the delivery by setting `status` to
**Done** (preserving the delivery's `acceptance_result` when no new `result` is
passed), or sends it back to the same Task Session by posting feedback on the
Timeline. For independent feedback during delivery, use `session_new`; a child
can report findings but cannot update the Task.

Direct Web messages sent to an active `in_progress` Task Session (such as
approving a tool action question with `answersQuestionId`) remain bound to the
Task generation and advance the progress clock. Normal `ask_user` questions in
Task detail submit via the Timeline so the answer steers the Task Session and
records in the Timeline.

## Session admission and access

Each scoped input binds one Task generation and one Session before native
admission. Access follows one rule:

- **Manager**: The Owner over HTTP, or an Assignee Bot top-level non-child,
  non-delivery Session on a trusted input (`user`, `wake`, or `child` on Main;
  `user` on another top-level Session; `automation` and untrusted origins are
  rejected). A Manager can perform all Task actions (`post`, `rename`, `start`,
  `in_review`, `done`, `cancel`, `reopen`). Creating a Task still requires a
  direct Owner user turn outside delivery. Reassignment, acceptance criteria
  edits, and tool-action question approvals remain Owner-only.
- **Task Session**: The responsible Session bound to the current generation of
  an `in_progress` Task. It can `post`, `rename`, submit `in_review` (with
  verified `result`, no unresolved blockers, and no other live work), or
  `cancel` its own delivery. Setting `done` or `ready` returns `ErrForbidden`.
- **Delivery scope**: A Task Session stays scoped while its Task is
  `in_progress` or `in_review` so it cannot act as a Manager, read unrelated
  Tasks, or accept independent channel/Automation/fork inputs until accepted or
  fenced. Children report to their direct parent and have no Board tools.

A reopen, cancel, close, or stop fences the old generation: it clears the
responsible Session, cancels its Monitors, and stops the old Session. Stopping
returns the Task to Ready. A historical Session link, report, external token,
or raw Monitor wake grants no decision right. Scope must still be current in
each mutation transaction.

Timeline entries sent to an `in_progress` Task Session queue a coalesced task
wake with `when_busy = 'steer'`. Native execution steers the running turn
directly after refreshing the wake body; ACP falls back to queueing in control
storage until the turn ends.

Dispatch with `session_new`, `session_fork`, or `session_send` keeps one
receipt for the turn and the direct-parent relationship. A follow-up binds
again. A result to the responsible parent is already its decision input;
Dex does not also wake it. Intermediate parents receive their own results.
Questions are answered in their original Session for action approvals, or via
Timeline for normal Task questions. Unscoped Fork and Automation targeting
cannot reuse a reserved Task Session.

Delivery uses the Bot's normal tool policy. ACP CLIs keep their own
permissions for native operations. There is no separate Task command
approval or command deduplication across different call keys. Never put
secrets in arguments. Inspect an unknown outcome before retrying a command.
A successful Process exit alone does not prove delivery.

## Waits, progress clock, and Main wakes

Use `monitor_create`, `monitor_list`, and `monitor_stop` for reminders,
checks, Processes, and trusted Source events. One Monitor is one `monitors`
row; the arguments select the kind. A top-level Session (including a Task's
responsible Session) can monitor an exact trusted Source event routed to its
Bot by setting the namespace, object, event type, revision, and deadline; no
prior `task_objects` link is required. A matching observation can predate
registration, and a different revision does not satisfy the condition. Outside
delivery, a match queues a normal Monitor wake, not a Board decision. In a
Task's delivery Session, scheduled event Monitors also appear as `wait`
blockers on the Task, and a match queues a scoped `monitor_ended` decision.
A scheduled timer counts as live work and does not block the Task.
Cancelling or expiring a delivery Session's Monitor clears the wait blocker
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
child Sessions, queued inputs, Processes, and Monitors). Dex tracks progress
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
- `stalled`: on a due check when an `in_progress` Task has no blockers, live
  work remains, and 2 hours have passed since `last_milestone_at` (records a
  System entry and sets `attention_reason = 'stalled'`).

Blocked Tasks never trigger `stopped` or `stalled`. Restart does not replay an
uncertain command. A legacy active Task with ambiguous scope keeps
`legacy_scope_unknown`.

## Storage and HTTP contract

`tasks` stores the projection and the responsible Session reference.
`task_inputs` binds submissions to the Task generation. `task_sessions`
records linked history, not authority. The append-only `task_entries` Timeline
records provenance and evidence. It does not copy Session history: a plain
Session link stays in `task_sessions`. Each entry has one `kind`. Bots and the
Owner post `note`, `decision`, or `artifact`. Dex writes `brief`, `status`,
`assign`, `execution`, `external`, `update`, and `tombstone`. Existing
`handoff` and `update` entries stay in the Timeline. The initial `brief` entry
supplies the Task goal. Tasks have no subtasks or dependencies. Event Monitors
live in the `monitors` table alongside timers and Processes and match against
trusted `events` rows; they do not add a polling loop. The native store owns
admission and results. See [Architecture](architecture.md).

`/api/tasks` accepts Task keys or UUIDs. `If-Match` protects edits. See the
[HTTP contract](../../api/openapi.yaml). The control event stream publishes
Board invalidations after durable changes. A change of Assignee replaces the
delivery Session.
