# Tasks

A Task is a work item with a stable key such as `T-42`. The Assignee Bot
owns delivery. A dedicated Session under that Bot owns execution. Main can
accept the Owner's request, triage attention wakes for its Bot with a bounded
resume, and close or cancel held work on a direct Owner-origin user turn. It
does not supervise all work for the Bot.

![A Task has one responsible Session; children report to their parent](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

## Board and lifecycle

Board (`/board`) groups work in three layers across Bots. Use `/board?bot=<id>`
to filter it. **Needs you** sits full-width at the top when items wait on the
Owner (all **In Review** Tasks, open `needs_attention` Tasks, pending questions,
CLI prompts, unconfigured Automations, and held events). Below it, open work
uses up to two columns: **In Progress** for active delivery and **Up Next** for
**Ready** Tasks. Blocked Tasks stay at
the top of their own column instead of a separate strip. **Completed** stays
collapsed at the bottom. Quick add creates a Ready Task without starting a
Session. Ready stays idle. Creating a Task in progress or moving it
to **In Progress** starts delivery. The Task stores the goal and acceptance
criteria. The initial decision and binding commit together.

Open a Task to see its Timeline, evidence, linked Sessions, execution and
wait state, and delivery result. The Timeline shows entries newest-first with
the Composer pinned directly above it. **Send** writes to the Timeline and
delivers the message to the responsible Session; **Note only** records a
Timeline note without waking the Bot or scheduling work. A blocker does not
count as active work. The Outbox tracks notification delivery, not the Task.

**Stop delivery** fences old Session inputs, approvals, waits, and external
claims before it signals cancellation, and returns the Task to **Ready**.
Starting or resuming delivery creates a new Session. Reassignment
also fences the old generation. Neither transfers questions, credentials,
or control of an old Session. Old Session IDs stay reserved. An unresolved
external effect remains evidence to inspect, not permission to retry it.

If the Owner requires review, the Bot submits its verified result with
`task_update` and sets the status to **In Review**. The Owner approves the
current revision (protected by `If-Match`) or requests changes. A change request
starts a new delivery Session. For independent feedback, use `session_new`. A child
can report findings but cannot approve the Task. Dex does not compare
results with a Git head. Check the current revision before submission.

Ordinary follow-ups in the delivery Session stay in its transcript. Messages
explicitly addressed to the Task and answers to pending questions also appear
on the Timeline. Both paths keep their Task binding for authorization and Stop.

## Session admission and access

Each scoped input binds one Task generation and one Session before native
admission. A delivery Session can read and make Task-local decisions for that
Task. Children report to their direct parent. They do not have Board tools.
On a direct user turn (Rule A), the Owner over HTTP or a non-child Bot operating
on its own Tasks can manage them: create top-level Tasks (when outside delivery),
post notes, rename, start, link direct child Sessions, close any open Task to
Done, cancel any open Task, or reopen a Done or Cancelled Task to Ready; closing
or cancelling fences any active delivery. Inside an active delivery Session
(Rule B), the responsible Session bound to the current generation of an In
Progress Task can post, rename, link objects or direct child Sessions, submit
for review or complete (when no Reviewer is set) with a verified result and no
unresolved blockers, or cancel its delivery on user, task wake, or child result
turns. During a Task attention wake (Rule C), Main can
call `task_update` with `action: "resume"` once per milestone to restart a failed
or stalled delivery without new user authorization. Non-user turns outside delivery
cannot close a Task. A reopen, cancel, close, or stop fences the old generation: it
clears the responsible Session, closes its waits, and stops the old Session.
Stopping returns the Task to Ready. Children cannot change the Task status.
A historical Session link, report, external token, or raw Monitor wake grants no decision
right. Scope must still be current in each mutation transaction.

Dispatch with `session_new`, `session_fork`, or `session_send` keeps one
receipt for the turn and the direct-parent relationship. A follow-up binds
again. A result to the responsible parent is already its decision input;
Dex does not also wake it. Intermediate parents receive their own results.
Questions are answered in their original Session. A conflicting Task selector
cannot consume them. Continue in a delivery Session binds its receipt to the
current Task generation. Unscoped Fork and Automation targeting
cannot reuse a reserved Task Session.

Delivery uses the Bot's normal tool policy. ACP CLIs keep their own
permissions for native operations. There is no separate Task command
approval or command deduplication across different call keys. Never put
secrets in arguments. Inspect an unknown outcome before retrying a command.
A successful Process exit alone does not prove delivery.

## Waits, recovery, and notifications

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

At startup and once a minute, the scheduler checks each due Task in its own transaction.
A failed check does not roll back another Task or its notice.
Settlement and the scheduler inspect current scope, pending inputs,
child Sessions, waits, Processes, and blockers. If no next step
remains, Dex records one recovery input per generation and verified
milestone. A check with no next step escalates. Live work without an active
Process or Monitor escalates as `queued_stalled` if the oldest queued input has
waited at least 20 minutes, or `execution_stalled` if the oldest admitted input
has run for at least 2 hours without a verified milestone; otherwise the check
defers quietly without posting a delay notice. When a Task needs attention and Main has not already resumed it since the last
verified milestone or Owner action, Dex wakes the Assignee Bot's Main Session
first. If Main settles or is stopped without resuming the Task, Dex sends the
Owner notice with Main's diagnosis when available. If Main already used its
single attention resume without subsequent verified progress or Owner action
(tracked from the Timeline status entry), Dex notifies the Owner directly.
Restart does not replay an uncertain command. A legacy active Task with
ambiguous scope needs Owner attention.

Decision and notification intent commit together. Notices use the original
Owner route when there is a saved submission. Otherwise the fact stays on
Board. Pending progress and Attention notices can be replaced. Resume, a
verified change, or closure withdraws obsolete notices that are not frozen.
Frozen delivery, decisions, and final notices stay independent. Delivery uses the existing Outbox, including quiet hours
and channel revocation checks; transport retries do not retry work.

## Storage and HTTP contract

`tasks` stores the projection and the responsible Session reference.
`task_inputs` binds submissions to the Task generation. `task_sessions`
records linked history, not authority. The append-only `task_entries` Timeline
records provenance and evidence. It does not copy Session history: a plain
Session link stays in `task_sessions`. Each entry has one `kind`. Bots and the
Owner post `note`, `decision`, or `artifact`. Dex writes `brief`, `status`
(including review decisions), `assign`, `execution`, `external`, `update`,
and `tombstone`. Existing `handoff` and `update` entries stay in the Timeline.
The initial `brief` entry supplies the Task goal.
Tasks have no subtasks or dependencies. Event Monitors live in the `monitors`
table alongside timers and Processes and match against trusted `events` rows;
they do not add a polling loop. The
native store owns admission and results. See [Architecture](architecture.md).

`/api/tasks` accepts Task keys or UUIDs. `If-Match` protects edits and review
decisions. See the [HTTP contract](../../api/openapi.yaml).
The control event stream publishes Board invalidations after durable changes.
A change of Assignee replaces the delivery Session.
