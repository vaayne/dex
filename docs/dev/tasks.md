# Tasks

A Task is a work item with a stable key such as `T-42`. The Assignee Bot
owns delivery. A dedicated Session under that Bot owns execution. Main can
accept the Owner's request. It does not supervise all work for the Bot.

![A Task has one responsible Session; Workers and review stay separate](../assets/task-board.png)

Source: [task-board.html](../assets/src/task-board.html).

## Board and lifecycle

Board (`/board`) shows open Tasks across Bots. Use `/board?bot=<id>` to
filter it. Quick add creates a Ready Task without starting a Session.
Backlog and Ready stay idle. Creating a Task in progress or moving it to
**In Progress** starts delivery. The Task stores the goal and acceptance
criteria. The initial decision and binding commit together.

Open a Task to see its Timeline, evidence, linked Sessions, execution and
wait state, and delivery result. **Send** goes to the responsible Session;
**Note only** does not schedule work. Board shows decisions, Workers and
Processes, queued inputs, waits, Owner input, and attention separately.
A blocker does not count as active work. The decision Summary reports a
notice state from the Outbox when there is one.

**Stop delivery** records an Owner command, not a lifecycle status. It
fences old Session inputs, approvals, waits, and external claims before it
signals cancellation. **Resume delivery** creates a new Session. Reassignment
also fences the old generation. Neither transfers questions, credentials,
or control of an old Session. Old Session IDs stay reserved. An unresolved
external effect remains evidence to inspect, not permission to retry it.

A Task with a Reviewer cannot go directly to Done. A Bot verifies the
agreement against actual evidence and submits `task_update` with the result,
Timeline references, the current revision, and the checked head if tracked.
A Bot Reviewer receives a separate review Session. The approval must match
`reviewSeq`. A changed tracked head invalidates prior verification. Requesting
changes returns the Task to In Progress in a new delivery Session.

## Session admission and access

Each scoped input binds one Task generation and one Session before native
admission. A delivery Session can read and make Task-local decisions for that
Task. Scoped Workers can read and post evidence; a Reviewer reviews the
current submission. Main can create a Task on a user turn. A historical
Session link, report, external token, or raw Monitor wake grants no decision
right. Scope must still be current in each mutation transaction.

Dispatch with `session_new`, `session_fork`, or `session_send` keeps one
receipt for the turn and the direct-parent relationship. A follow-up binds
again. A result to the responsible parent is already its decision input;
Dex does not also wake it. Intermediate parents receive their own results.
Questions are answered in their original Session. A conflicting Task selector
cannot consume them. Raw Continue, unscoped Fork, and Automation targeting
cannot reuse a reserved Task Session.

Scoped work defaults to Task-local tools, evidence, and constrained
delegation. API models and ACP CLIs use the same Task binding and Dex tool
gate. The CLI keeps its configured permissions. Dex tool approval does not
control CLI-native shell, files, or MCP tools. A command inside `monitor_create`
requires the Owner's exact approval, including complete arguments and the
Session's resolved directory, workspace, and Runner enrollment. An ACP turn
pinned to another target cannot ask for approval or run the command. The work
registration transaction checks the approval against the current scope and
uses it once. Do not include secrets in arguments. Dex rejects Task command
arguments that match the Bot's existing Vault mask before passing them to
policies. It also checks that mask before creating any tool approval question.
Task commands do not accept vault or environment overrides. A claimed command cannot be replayed through a new
call key. An unknown outcome is an inspection obligation. A successful
Process exit is not proof of delivery or authorization for another command.

## Waits, recovery, and notifications

Use `monitor_create`, `monitor_list`, and `monitor_stop` for reminders,
approved checks and Processes, or trusted Source event conditions. An event
Monitor belongs to the responsible Session. It requires a linked Source
object, event type, revision, and deadline. Required events share one target
and checked revision. An ordinary Source result satisfies only a matching
condition on its own revision. Only a trusted, single-object current-head
snapshot can move the target. It resets all required conditions on that
object and retires stale acceptance or review. Exact evidence already
observed on the new head can satisfy those conditions in the same transaction.
A later completion on an old revision cannot move the target back. Conflicting
heads at the same upstream time block acceptance until a newer snapshot.
Monitor registration cannot select an older head. Source text remains in the
Timeline. Stopping or expiring a Monitor does not satisfy a condition.

A scoped reminder or check sends its saved prompt as bounded data in the
Task decision. A Process with an exit wake needs one scoped decision; an
active waiter sees the result in the same turn. A Process with `wake:none`
only updates work and recovery state. Stop cancels checks on the retired
Session. An in-flight check can retain an unconfirmed outcome; Dex does not
replay it.

Settlement and the existing scheduler inspect current scope, pending inputs,
Workers, waits, Processes, external leases, and blockers. If no next step
remains, Dex records one recovery input per generation and verified
milestone. A check with no next step escalates. Verified progress or Owner
resume reopens the budget. A silent live obligation gets a delay update
without starting another Worker. Restart does not replay an uncertain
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
records provenance and evidence. The initial brief in the Timeline supplies
the Task goal. Dependencies link siblings. Event Monitors use the existing
`task_waits` and Source event tables; they do not add a polling loop. The native
store owns admission and results. See [Architecture](architecture.md).

`/api/tasks` accepts Task keys or UUIDs. `If-Match` protects edits and
`reviewSeq` protects approval. See the [HTTP contract](../../api/openapi.yaml).
The control event stream publishes Board invalidations after durable changes.
A new Reviewer gets a new review sequence, not a new delivery generation.
A change of Assignee or a stale acceptance returns the Task to delivery.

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
