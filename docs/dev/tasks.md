# Tasks

A Task is a work item with a stable key such as `T-42`. The Assignee Bot
owns delivery. A dedicated Session under that Bot owns execution. Main can
accept the Owner's request. It does not supervise all work for the Bot.

![A Task has one responsible Session; children report to their parent](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

## Board and lifecycle

Board (`/board`) shows open Tasks across Bots. Use `/board?bot=<id>` to
filter it. Quick add creates a Ready Task without starting a Session.
Backlog and Ready stay idle. Creating a Task in progress or moving it to
**In Progress** starts delivery. The Task stores the goal and acceptance
criteria. The initial decision and binding commit together.

Open a Task to see its Timeline, evidence, linked Sessions, execution and
wait state, and delivery result. **Send** goes to the responsible Session;
**Note only** does not schedule work. A blocker does not count as active work.
The Outbox tracks notification delivery, not the Task.

**Stop delivery** records an Owner command, not a lifecycle status. It
fences old Session inputs, approvals, waits, and external claims before it
signals cancellation. **Resume delivery** creates a new Session. Reassignment
also fences the old generation. Neither transfers questions, credentials,
or control of an old Session. Old Session IDs stay reserved. An unresolved
external effect remains evidence to inspect, not permission to retry it.

If the Owner requires review, the Bot submits its verified result with
`task_update` and sets the status to **In Review**. The Owner approves the
current `reviewSeq` or requests changes. A change request starts a new
delivery Session. For independent feedback, use `session_new`. A child
can report findings but cannot approve the Task. Dex does not compare
results with a Git head. Check the current revision before submission.

Ordinary follow-ups in the delivery Session stay in its transcript. Messages
explicitly addressed to the Task and answers to pending questions also appear
on the Timeline. Both paths keep their Task binding for authorization and Stop.

## Session admission and access

Each scoped input binds one Task generation and one Session before native
admission. A delivery Session can read and make Task-local decisions for that
Task. Children report to their direct parent. They do not have Board tools.
On a direct user turn, Main and ordinary top-level Sessions can create Tasks,
post notes and rename open Tasks assigned to their Bot, and start unreserved
Ready or Backlog work. They cannot take over a running delivery or accept it.
A historical Session link, report, external token, or raw Monitor wake grants no decision
right. Scope must still be current in each mutation transaction.

Dispatch with `session_new`, `session_fork`, or `session_send` keeps one
receipt for the turn and the direct-parent relationship. A follow-up binds
again. A result to the responsible parent is already its decision input;
Dex does not also wake it. Intermediate parents receive their own results.
Questions are answered in their original Session. A conflicting Task selector
cannot consume them. Raw Continue, unscoped Fork, and Automation targeting
cannot reuse a reserved Task Session.

Delivery uses the Bot's normal tool policy. ACP CLIs keep their own
permissions for native operations. There is no separate Task command
approval or command deduplication across different call keys. Never put
secrets in arguments. Inspect an unknown outcome before retrying a command.
A successful Process exit alone does not prove delivery.

## Waits, recovery, and notifications

Use `monitor_create`, `monitor_list`, and `monitor_stop` for reminders,
checks, Processes, and trusted Source events. Outside delivery, a top-level Session can monitor an exact trusted event
routed to its Bot without a Task. A match queues a normal Monitor wake, not a
Board decision. A condition with no matching destination expires silently.
The responsible Session can wait for a specific event on a linked Source object. Set the event type,
revision and deadline. A matching observation can predate registration.
A different revision does not satisfy the wait or change its target.
Stopping or expiring a Monitor does not satisfy a condition.

A scoped reminder or check sends its saved prompt as bounded data in the
Task decision. A Process with an exit wake needs one scoped decision; an
active waiter sees the result in the same turn. A Process with `wake:none`
only updates work and recovery state. Stop cancels checks on the retired
Session. An in-flight check can retain an unconfirmed outcome; Dex does not
replay it.

At startup and once a minute, the scheduler checks each due Task in its own transaction.
A failed check does not roll back another Task or its notice.
Settlement and the scheduler inspect current scope, pending inputs,
child Sessions, waits, Processes, external leases, and blockers. If no next step
remains, Dex records one recovery input per generation and verified
milestone. A check with no next step escalates. Verified progress or Owner
resume reopens the budget. A silent live obligation gets a delay update
without starting another Session. Restart does not replay an uncertain
command. A legacy active Task with ambiguous scope needs Owner attention.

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
Session link stays in `task_sessions`, and only a change of primary Session is
a Timeline decision. The initial brief in the Timeline supplies
the Task goal. Dependencies link siblings. Event Monitors use the existing
`task_waits` and Source event tables; they do not add a polling loop. The native
store owns admission and results. See [Architecture](architecture.md).

`/api/tasks` accepts Task keys or UUIDs. `If-Match` protects edits and
`reviewSeq` protects approval. See the [HTTP contract](../../api/openapi.yaml).
The control event stream publishes Board invalidations after durable changes.
A change of Assignee replaces the delivery Session.

## External agents and Runners

The Owner can attach an external run with `dex task attach --task T-42
--harness codex`. The response supplies a one-time `taskToken`. Use
`DEX_TASK_TOKEN` and `DEX_TASK_SERVER` for scoped read, post, heartbeat, and
finish. Do not put the token in tool or command arguments. Use HTTPS on
remote servers.

The token binds one execution, Task, and lease epoch. Reads, writes, and
heartbeats check the same current Task generation, lifecycle, lease, and
token. Restart keeps obsolete leases for history but does not extend them.
Attaching and resuming use Owner authority.
Resume does not transfer the workspace or Runner identity. A lost claim
returns `409` with `claim_lost`. An unknown token returns `401`. A terminal
result is evidence for the responsible Session. It does not complete the Task.
