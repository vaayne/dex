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

## Built-in Bots

Keep [startup](../../internal/app/app.go) and the existing default Bot
(`default`, initially named Dex). Use it for first contact. Retain its
name, model, instructions, Channels, notifications and history. A new
installation starts with no Projects.

Reserve a separate Bot ID, `coordinator`, for all Projects. Create this
Bot once when the Owner creates the first Project. Use the existing
[Bot creation rules](../../internal/bot/bot.go) for available model
defaults, thinking level and fallback. Copy those values once. Keep
Coordinator's instructions, memory, home and Channel bindings separate.
If no model is usable, preserve the draft and offer Coordinator setup.
Later changes to Dex do not overwrite Coordinator. Apply the usual tool
and access checks to both Bots. Protect both built-in IDs from deletion.

Do not claim a user Bot by display name. Check for a reserved ID collision
on upgrade. Stop Project setup on a conflict and keep direct chat available.
Use the [Project schema](project-schema.md) for the creation transaction.

## Resolve Main

- A Bot link opens the [existing Main](../dev/sessions.md) for that Bot.
  Its Project ID is null. Keep Channel input on the same Bot Main.
- A Project link resolves the Project by ID. Open its saved
  `main_session_id` under Coordinator. Check the Bot, Project and key.
  Concurrent opens return the same Session. Opening a page never creates
  a replacement for missing history.
- Pass the resolved Bot and Session IDs to history, input and stream
  handlers. Scope drafts and unread state to the Session. Carry the
  stored Project ID, including null, through dispatch, retries and
  publication. The selected page never changes a submitted request.

Keep the [Task permission check](../../internal/task/acl.go). A Project
Main can request work and receive child results. It cannot use the
Assignee's Bot Main privileges. The check also applies when Coordinator
itself takes the Task. Its own `main` receives the review wake. The
Owner can review from the Project card. A wake in Coder Main for Cherry
identifies the Task. It does not switch the context of Coder's direct
chat or grant it Cherry's workdir.

## One Task from request to review

![Coordinator assigns a Cherry Task to Coder. The Owner acts on the same Task in Cherry Main.](../assets/project-delivery.png)

[Sequence source](../assets/src/project-delivery.puml)

1. **Assign.** Resolve the Project from the requesting Session. Use
   `assigneeBotId` to choose the Bot responsible for the Task. Store one
   Task and its optional Project reference. Link the Task by ID in the
   requesting conversation.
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
   Keep the execution transcript in its original Session. A wake passes
   only the Task reference and review information. It never adds Project
   notes or settings to the Bot Main.
4. **Act.** Use the [existing Task actions](../dev/tasks.md#timeline-messages-and-answers).
   The Owner acts on the original Task through authenticated controls.
   The Assignee's Main keeps its current tool permissions. Feedback
   resumes the current delivery. Acceptance sets `done`. A summary
   from Coordinator cannot accept work or authorize external actions.

Coordinator can read Task state to summarize progress in the Project
conversation. Derive each card from the saved Task ID and Project ID.
Check the Task revision and delivery generation before applying a change.
Refresh the Task after a reconnect. A stale card cannot act on a different
delivery. For direct chat, keep the card in that Bot's Main. The global Board
links to the same record. No Project conversation is created.

## Context and access

- For direct chat, use the Bot's own instructions, memory and tools.
  Keep system and permission rules in force. Only load Project instructions
  and relevant Project material when the Session has a Project. For delivery,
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

## Home, workdir and execution

Keep [Bot home](../../internal/bot/bot.go) under
`<data dir>/agents/<bot-id>/`. The [local workspace](../../internal/runner/local.go)
is its `workspace/` directory. A [remote Runner](../remote-machines.md)
resolves a workspace for the same Bot ID on that machine. File tools
start in the workspace when no other directory applies. Keep the
control database and private Bot data out of the working directory.

1. Use the saved Session override. An Automation bound to a Session
   uses that Session's selection. For an unbound run, use the schedule's
   explicit workdir if it has one.
2. If the request has a Project and no override, use the Project workdir
   when available. Direct chat has no Project to consult. Apply the
   same rule to cross-Bot work. Do not copy the sender's Bot workspace
   into another Bot.
3. With no selection, use the runtime's permitted workspace for the
   executing Bot. Two Projects that use the same Bot can share this
   directory. Use separate workdirs when files must stay apart.
   Keep the existing local default. A missing Project
   workdir does not request a cloud Runner. A future runtime can allocate
   a temporary directory. Keep its actual path out of saved defaults.
   No repository checkout or file transfer follows from a Project ID.

Reject a missing or forbidden explicit location. For a temporarily
offline Runner, keep the existing wait or skip rules. Never redirect
work to a different machine. Check the [CLI provider Runner](../dev/sessions.md#oar-cli-providers)
separately from the Runner that owns files.

Resolve the effective location at admission. Use the same binding for
tools, retries and fallback within that input. A change to a Project
default affects the next new execution without a pinned override.
Keep pending and active work on its admitted target until settled.
Before a new execution changes the target, check the existing Runner
lock, pending receipts and native resume conditions. Preserve the
business Session and transcript. Start a new native context only if
the handoff is safe. Otherwise stop and show the reason. Never replay
an uncertain external effect or move files as part of this change.

## Existing work and recovery

- **Upgrade.** Existing work has no Project. Preserve Bot homes, IDs,
  effective directories, links and history. A rename changes labels only.
- **Schedules.** Resolve the Bot and Project from the saved Automation.
  Check both on a bound Session at save time and
  [before dispatch](../dev/automations.md#schedule-and-target). Skip
  incompatible runs with a reason. Keep Bot tool permissions unchanged.
- **Stop and reassign.** Use the [current delivery rules](../dev/tasks.md#session-admission-and-access).
  Invalidate the old generation. Preserve Project, Task key and Timeline.
  A previous Assignee cannot submit a late result. Coordinator still runs
  the Project conversation.
- **Retry.** Reuse input receipts and delivery bindings after restart.
  Reject a missing Project or unavailable Bot. Do not fall back to general
  chat or repeat a settled external action.

## Acceptance checks

1. Start with zero Projects. Open Dex and send a message. Verify the
   Bot Main, its workspace and its own instructions. Create work from
   that chat. Find it under No project without creating a Project.
2. Create Cherry and a Project named Dex. Open Cherry in two windows.
   Both use one Session. Verify distinct IDs, histories and drafts for
   both Projects, Dex Main and Coordinator Main. Rename the default Bot.
   Reopen its old Channel and verify the original conversation.
3. Ask Coder directly, then assign identically titled fixes in Cherry
   and Dex to the same Coder. Verify three separate Sessions, two Task
   keys and one copy of Coder's process. Put a unique marker in each
   Project's instructions and notes. Check the admitted inputs for
   missing or foreign markers. Check the selected Runner and directory.
4. Request a short inspection in Cherry. Verify one child report to
   Cherry, no Task and no new chat destination. Switch to Dex while
   the report is in flight. The report still returns to Cherry.
5. Request changes on a Task card. Verify that the same delivery resumes.
   Accept on Board and check the card. Repeat with Coordinator as
   Assignee. Only the Owner or the Assignee's actual Main can accept.
   Reassign a Task, restart and submit an old result. Reject it.
6. Change Cherry's workdir while an input runs. Check its retry and
   the next new execution. Preserve the original transcript. Disconnect
   the new Runner. Verify no implicit switch to local execution.
7. Upgrade an existing Bot, Session and Automation. Check IDs, bindings
   and paths. Reject a schedule target in the wrong Project, including
   a null mismatch. Check skipped runs. Publish a Cherry Artifact from
   Coder and a second Version from Designer. Reject an append from
   direct chat. Keep old links and both publisher IDs.
