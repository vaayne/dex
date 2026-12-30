# Project architecture and delivery

> **Target design for review.** This is a contract for future implementation.
> The [current architecture](../dev/architecture.md) and
> [current Task rules](../dev/tasks.md) still apply to released builds.
> See [terms](projects-and-task-delegation.md) and
> [navigation](project-navigation.md) for the product behavior.

## Ownership and boundaries

Use the existing control service, engine and Runner boundaries. Project
selection adds a reference to the work. It creates no execution process.
The same Project ID can appear in work by several Bots. A Bot can act in
several Projects at the same time without changing its defaults.

| Boundary                              | Owns                                                                                          | Must preserve                                                                             |
| ------------------------------------- | --------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| Web and native clients                | Navigation, draft choices, presentation and focus                                             | Use server IDs, counts and allowed actions. A route parameter grants no access.           |
| Control services and `control.sqlite` | Project identity, workdir choices, limits, work references, Task roles, receipts and Timeline | Validate writes and bind each execution to the correct Bot, Session and current delivery. |
| Engine and per-Bot execution store    | Model selection, prompt assembly, execution history and native admission                      | Use the executing Bot's identity. Keep transcripts in their existing Sessions.            |
| Runners and CLI providers             | File operations, commands and CLI processes on the selected machines                          | Enforce effective limits before execution. Report an unavailable target.                  |

Keep Project knowledge in the [existing memory store](../dev/bots.md#memory).
Use a stable Project reference to find it. A rename must not orphan notes.
Keep credentials in the existing Vault and provider services. A Project
must not contain copies of Bot configuration, credentials or transcripts.

## Record relationships

The following are logical relationships. Storage names, API paths for new
resources and physical indexes remain implementation choices.

- **Project** has one immutable ID, an editable name, optional instructions,
  zero or more workdirs and optional Runner limits. A workdir identifies
  one Runner and one directory. A default is a preference. A limit applies
  to all execution for that Project.
- **Session** has one Bot and an optional Project. Keep Project identity
  fixed for the conversation. A child inherits the Project. Forks that
  copy history keep the same Project. Use a fresh Session for a different
  Project. Main stays a general entry point for its Bot.
- **Task** has an optional Project, one Assignee and at most one explicit
  Executor. The effective Executor is the explicit Bot or the Assignee.
  A Task can exist before it has a delivery Session. During delivery the
  responsible Session must belong to the effective Executor and match the
  Task's Project. A child cannot become that Session by posting evidence.
- **Automation** has one Bot and an optional Project. A run records the
  effective Project, Bot, Session and location. A later schedule edit cannot
  relabel past runs. A change of Project on a schedule requires a compatible
  Session for the next run.
- **Artifacts and attachments** retain their existing provenance and access
  rules. Derive links from the Task and Session. Never rewrite the upload
  Bot ID to match the Executor.

### Changes over time

Create a Project with a name. A rename updates labels through the ID.
Changing the default workdir affects new selections. Do not move an
existing Session between machines as a side effect. Apply edited
instructions to the next admitted input. Recheck current limits even
when a Session reuses an earlier location.

Do not infer membership from `cwd`, repository origin, title or Bot name.
Keep existing directory APIs and saved paths valid. Existing Sessions,
Tasks and Automations start without a Project. Existing Tasks use the
Assignee for execution. The design requires no bulk conversion or deletion
of Bots. Project removal and bulk history moves are outside this scope.

## Admission and isolation

All entry points use the same checks. Cover HTTP, Bot tools, channel
requests, scheduled inputs, monitor commands and recovery after restart.

1. Resolve the requesting identity, action and work record. Validate the
   Bot and Project references. An explicit missing Project is an error.
   Only an omitted Project can mean general work.
2. For ordinary work, start with the selected Bot. For Task delivery, use
   the effective Executor. Resolve a compatible workdir. Prefer an explicit
   choice, then a configured Project default, then the Bot default if the
   Project has no workdirs. When several locations are possible and none
   is selected, request a choice. Never guess from the directory name.
3. Check the caller's authority, the executing Bot's access and Project
   limits together. A restriction can narrow access only. Validate the
   [workdir and provider Runners](../dev/sessions.md#oar-cli-providers)
   separately. A provider fallback must pass the same check. An explicit
   `runnerId` on a tool, a child, a fork or a retry cannot bypass a limit.
4. Bind the resolved IDs and location to the accepted input. If the
   selection changed during preflight, discard the stale decision and
   revalidate. Use stable request IDs on retries. Never resubmit a settled
   external action because a client reconnected.
5. Assemble only the relevant Owner, Bot, Project, directory and Task
   context. Use [existing skill and directory rules](../dev/skills-and-integrations.md).
   Load the Executor's methods once. Send the goal, criteria and permitted
   evidence. Keep unrelated Main history and private Bot memory out of the
   handoff. A memory entry or repository instruction cannot expand authority.

If policy blocks execution, report the exact conflict and take no action
on another machine. If the target is temporarily offline, preserve the
target and use the existing wait or skip behavior. If the product cannot
enforce a requested restriction, do not advertise it as isolation.
[Local Runner limitations](../product.md#non-goals) still apply.

## One delegated delivery

The Assignee's Main keeps the review path. The Executor gets a top-level
Task Session with the full delivery role. A direct child would receive
only one step. The example shows a single correction before acceptance.

![The Assignee requests a correction and the same Executor Session submits revised evidence](../assets/project-delivery.png)

[Sequence source](../assets/src/project-delivery.puml)

| Action            | Authority                                      | Durable effect                                                                                                     |
| ----------------- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| Delegate          | Owner or authorized Assignee Main              | Keep the Assignee, Project, Task key and Timeline. Select the Executor before starting delivery.                   |
| Submit for review | Current responsible Session with a bound input | Require evidence, resolved blockers and no other live delivery work. Set `in_review` and wake the Assignee's Main. |
| Request changes   | Owner or authorized Assignee Main              | Append feedback, return to `in_progress` and resume the same Session and generation.                               |
| Accept            | Owner or authorized Assignee Main              | Set `done` and retain the evidence. Grant no release or deployment permission.                                     |

Preserve existing checks on the source of each input. A child report, a
system notice or a Timeline post cannot grant approval. When the same
Bot holds both responsibilities, its Task Session still cannot approve its
own result.

### Stop, replace and recover

- **Stop**. Invalidate the active generation before cancellation reaches a
  Runner. Stop its scoped work and withdraw pending inputs. Preserve the
  Timeline. A late reply cannot close, restart or change the Task.
- **Change Executor**. Treat a change during delivery as a handoff. End the
  old generation first. Record the change on the Timeline. Recheck the
  new Bot and Project before starting a new delivery. Never reuse a Session
  from another Bot or Project. Retry a failed handoff on the same Task.
- **Reassign** changes who manages and accepts the Task. If the Executor
  followed the Assignee, it follows the new Assignee. Display any explicit
  Executor before confirming reassignment. Keep existing generation checks.
- **Recover**. Use the stored delivery binding and the input receipt.
  A repeated wake or network retry must not create a second Task Session,
  second Timeline entry or second review. Block if a required Bot no longer
  exists. Never substitute another Bot silently.

## Changes at existing boundaries

These are integration points for the future change. They describe what
to check when the Assignee and the execution Bot differ.

1. **Task control.** Update [delivery selection](../../internal/task/delivery.go),
   [access checks](../../internal/task/acl.go) and
   [delivery queries](../../internal/db/queries/task_delivery.sql) together.
   The current initial workdir lookup matches the source Bot. Explicitly
   resolve the Project for cross-Bot delivery. Keep review wakes with
   [the Assignee](../../internal/task/reconcile.go). Route instructions,
   monitor waits, attachments and stop requests to the actual delivery.
2. **Work reads.** [Board](../../internal/server/board.go) and
   [work lists](../../internal/server/work.go) must use the real Session
   owner for delivery links. Carry both Bot identities. Task cards and
   detail views consume the same reference. A delegated Task must appear
   once across both Bots in an unfiltered view.
3. **Scheduling.** Extend the [existing preflight](../dev/automations.md#schedule-and-target).
   Check Bot and Project at save time and again before dispatch. If a bound
   Session is incompatible, report the skipped run. Never switch Sessions
   to make a bound schedule succeed.
4. **Public contracts.** Keep OpenAPI, generated clients, tool descriptions
   and web and native routes consistent. The write response identifies the
   saved record and its current delivery. Invalidate affected lists and
   detail views after commit. Clients must not infer success from a stream
   event alone.

### Read model and cache

Use one server projection for [Home and its filters](project-navigation.md#which-rows-appear).
Reuse the existing work list's Task grouping and keep Board's delivery
groups. Resolve eligible roots before filtering or pagination. A related
run cannot produce a second action count. Filter by Project ID, work
kind, attention and query. Count distinct matching roots. For the Needs
you count, apply scope and query across all kinds. A Bot filter for work
includes managed and executed Tasks. Label the two responsibilities in
detail.

Cache by scope, filter, query and page. Use stable keys per root across
updates. On a status transition refresh both the old and new lists, the
detail and the affected counts. After a stream gap, refetch a snapshot.
When clearing unread state, acknowledge only the displayed versions.
Do not clear a pending decision. Board retains its global attention
semantics, including setup and held events outside the Home work list.

## Delivery order

1. Separate delivery from review for Tasks without a Project. Test the
   current same-Bot path and the delegated path. Preserve explicit work
   limits throughout the handoff. Refuse a handoff that cannot enforce them.
2. Add Project identity, location selection and policies to control.
   Extend the existing directory picker with a separate Project choice.
   Verify ordinary and delegated inputs before enabling Project creation.
3. Connect scheduled work, memory lookup, scoped work queries and the
   shared navigation. Enable the new Home only when filtering, attention
   and deep links agree on both clients.

Each step must preserve existing owner data and old links. Do not convert
Bots to Projects or infer an Executor from a previous child Session.

## Implementation checks

Use two Bots and two Projects with the same directory name on different
Runners. Keep one Project restricted to one machine. Also keep a Session,
a Task and a schedule without a Project.

| Exercise                                                                        | Observable result                                                                                           |
| ------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Open the same Task from Home, Project, Board and the Executor's work list.      | One key and Timeline. Open Session reaches the Executor. Back restores the source view.                     |
| Delegate, submit, request changes, restart and accept. Replay the review input. | One active Session before acceptance. Only the Assignee Main receives the review wake. No duplicate effect. |
| Stop or replace the Executor while work is pending. Deliver the old reply.      | The new generation is unchanged. The old Session cannot approve or submit.                                  |
| Try a disallowed CLI host, explicit tool target, child, monitor and schedule.   | Each path refuses the target before work leaves the permitted machine.                                      |

Also check that a Project rename preserves history, an Automation mismatch
produces a visible failure or skip, and an unscoped Task still follows its
original path. Verify the [client checks](project-navigation.md#navigation-and-failure-checks)
against the same data on Web and native.
