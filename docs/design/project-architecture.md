# Project architecture

> **Target design.** Read [the product model](projects.md) and
> [desktop interactions](project-navigation.md) first. The
> [current architecture](../dev/architecture.md) describes released builds.

## Reuse the existing system

| Boundary                              | Existing responsibility                                   | Change for Projects                                                                             |
| ------------------------------------- | --------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| Client                                | Select work and show the transcript                       | Resolve a destination to its Main. Link the original Task.                                      |
| Control and `control.sqlite`          | Store Bots, Sessions, input receipts, Tasks and schedules | Store Project identity and references. Validate the target. Route updates to the right Project. |
| Engine and each Bot's execution store | Run a Session and retain its transcript                   | Assemble context for the Bot and Project of the admitted input.                                 |
| Runner and provider                   | Run commands and model requests                           | Use the selected Bot's configuration within the allowed locations.                              |

Use the Bot with ID `default` that [startup](../../internal/app/app.go)
already creates. Coordinator is its product role. Identify it by ID even
if the Owner changed its name. Keep its existing name, model, instructions,
credentials, Main history and Channel bindings on upgrade. Show its role
in the sidebar. Create no Bot per Project.

## Resolve Main

A **Project** has a stable ID, a name and optional instructions, references
and default workdir. A **Session** belongs to one Bot. It can also have
one Project. The Project stays fixed for the life of that Session.

| Destination              | Session owner | Stable lookup                                              |
| ------------------------ | ------------- | ---------------------------------------------------------- |
| Direct chat with any Bot | Selected Bot  | Existing Bot ID and channel key `main`                     |
| Project chat             | Coordinator   | Built-in Bot ID and a distinct key derived from Project ID |

Use the [existing Session lookup](../dev/sessions.md) and its uniqueness
constraint. For example, reserve `project:<id>` as an internal key. Resolve
it in control after validating the Project. Concurrent opens must return
the same Session. A child or Task Session with the same Project has its
own key and cannot satisfy this lookup.

Carry one optional `projectId` on Sessions, Tasks and Automations.
Bind it when the work starts. Derive it from the parent for child
Sessions and from the Task for delivery. Do not accept a conflicting
Project on a follow-up. A direct Bot Main has no Project.

Return the actual Bot ID and Session ID to the existing message, history
and stream paths. Keep each Project's draft and execution context separate.
Use the stored Project on each input. A sidebar selection, a Bot name
or a directory must never decide where a pending reply goes.

Keep the [Task permission check](../../internal/task/acl.go)
for an Assignee's Bot Main. Giving a Project its own conversation must
never grant that Session the authority of the Bot's `main` channel.
This also applies when Coordinator takes the Task itself.

## One Task from request to review

![Coordinator assigns a Cherry Task to Coder. The Owner acts on the same Task in Cherry Main.](../assets/project-delivery.png)

[Sequence source](../assets/src/project-delivery.puml)

1. **Assign.** Resolve the Project from the requesting Session. Use
   `assigneeBotId` to choose the Bot responsible for the Task. Store one
   Task and its Project reference. Link the Task by ID in Project Main.
   Keep the same Task key and Timeline on Board.
2. **Deliver.** [Task delivery](../../internal/task/delivery.go) creates
   or resumes the Assignee's Task Session. Require the same Project and
   Assignee before reuse. Bind the current generation to that Session.
   A [child Session](../dev/sessions.md#cross-bot-sessions) inherits the
   Project and reports to its direct parent.
3. **Review.** Only the current Task Session can submit `in_review`.
   Keep the [existing wake](../../internal/task/reconcile.go) for the
   Assignee's Bot Main. Use the same committed Task state for the card
   in Project Main. Send the Task reference and the change that needs
   attention. The card reads Task state without a second review wake.
   Keep the execution transcript in its original Session.
4. **Act.** Use the [existing Task actions](../dev/tasks.md#timeline-messages-and-answers).
   The Owner acts on the original Task through authenticated controls.
   The Assignee's Main keeps its current tool permissions. Feedback
   resumes the current delivery. Acceptance sets `done`. A summary
   from Coordinator cannot accept work or authorize external actions.

Coordinator can read Task state to summarize progress in the Project
conversation. Derive each card from the saved Task ID and Project ID.
Check the Task revision and delivery generation before applying a change.
Refresh the Task after a reconnect. A stale card cannot act on a different
delivery. Tasks without a Project keep the current Bot and Board behavior.

## Context and access

- Load the working Bot's model and methods. For a Project, add its
  instructions, relevant material and the current request. For delivery,
  include the Task goal and acceptance criteria. Keep reusable skills
  on the Bot. Use Project instructions for local conventions. If a Project
  instruction conflicts with an access limit, enforce the limit.
- Keep Project notes under the stable Project ID in the [existing memory
  repository](../dev/bots.md#memory). Do not write Project facts to shared
  or Bot memory by default. A new assignment to the same Bot must not
  automatically load another Project's notes, drafts or transcript.
- Project context does not grant access or provide a sandbox. Current
  [cross-Bot reads and shared Artifacts](../dev/sessions.md#cross-bot-sessions)
  have their own access rules. Check the caller, Bot, target and applicable
  limits before reading material or running tools. Preserve attachment
  provenance. A prompt or path alone cannot isolate files.
- Resolve a permitted workdir from an explicit choice, the Project default
  or the Bot default, in that order. Reject an invalid explicit choice.
  Check the [CLI provider Runner](../dev/sessions.md#oar-cli-providers)
  separately. Apply the same limits to children, retries, fallback
  providers and scheduled inputs. Stop if a required limit cannot hold.

## Existing work and recovery

- **Upgrade.** Start existing Sessions, Tasks and Automations without a
  Project. Preserve directory fields and old links. Renaming a Project
  changes labels only. Editing a default workdir cannot move active work.
- **Schedules.** Keep each Automation on one Bot. If it has a Project,
  its runs inherit that Project. For a bound Session check both Bot and
  Project at save time and [before dispatch](../dev/automations.md#schedule-and-target).
  Skip an incompatible run with a reason. Preserve prior run history.
- **Stop and reassign.** Use the [current delivery rules](../dev/tasks.md#session-admission-and-access).
  Invalidate the old generation. Preserve Project, Task key and Timeline.
  A previous Assignee cannot submit a late result. Coordinator still runs
  the Project conversation.
- **Retry.** Reuse input receipts and delivery bindings after restart.
  Reject a missing Project or unavailable Bot. Do not fall back to general
  chat or repeat a settled external action.

## Acceptance checks

1. With only the built-in Bot configured, create Cherry and ask a question.
   Open Cherry in two windows. Both resolve to one Main, distinct from
   Coordinator's direct chat. No extra Bot or model setup appears.
2. Assign identically titled fixes in Cherry and Dex to one Coder. Verify
   two Task keys, two delivery Sessions and one copy of Coder's process.
   Change the active Project while a result arrives. Only the originating
   card updates. Check each input for the other Project's test marker.
3. Ask Coder for a short inspection. Verify one child report to the
   parent, no Task and no new chat destination.
4. Request changes from the Cherry card. Verify the same delivery resumes
   and Dex is unchanged. Accept via Board. Confirm Cherry reflects
   `done`. Verify Project Main cannot call the Assignee-only action.
5. Stop or reassign a Task, restart and replay an old result. Verify no
   duplicate delivery and no stale acceptance. Remove access to a required
   location and verify the next attempt stops.
6. Open an existing Bot Main, historical Session and schedule. Confirm
   their original links and workdirs still work. Verify a schedule bound
   to the wrong Project cannot run.
