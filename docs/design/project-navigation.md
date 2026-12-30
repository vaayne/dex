# Desktop navigation and components

> **Target design.** See [Projects and the built-in Coordinator](projects.md)
> for the terms and [Project architecture](project-architecture.md) for the
> checks behind each action.

## Sidebar

Use one sidebar. Its primary destinations open conversations directly.
The selected row tells the Owner where the next message will go.

![Cherry Main with a Task assigned to Coder and one message field](../assets/project-navigation.png)

[Layout source](../assets/src/project-navigation.html). This figure shows
the desktop structure. Use the [existing visual system](../../DESIGN.md)
for the controls.

1. **Search and Coordinator.** Keep global search. Show Coordinator once
   at the top. It opens the built-in Bot's general Main.
2. **Projects.** Show a folder and the Project name. Select Cherry to
   open Cherry Main. The add action asks for a name and opens that Main.
   Show optional instructions and workdir in Project settings.
3. **Bots.** Show custom Bots with their avatars. Select Coder to open
   Coder Main. The add action opens the existing Bot setup. Both lists
   collapse independently. Keep their order stable as work progresses.
4. **Workspace.** Keep Board, Automations, Artifacts, Integrations and
   Settings accessible. Keep the existing workspace and quota controls.
   Board is the place to browse work by status.

Use the existing resizable [Sidebar](../../apps/web/src/components/sidebar.tsx).
Keep the Project and Bot lists scrollable above the footer. A matching
name in both lists is valid. Distinguish them by group, icon and ID.
Do not nest Sessions, schedules or Tasks under a row.

## One conversation per destination

- **Open.** Go straight to the transcript and composer. A new Project opens
  an empty conversation with a ready composer. If the built-in Bot has no
  usable model, offer its setup and preserve the draft. Opening the page
  sends no model request.
- **Orient.** In a Project, show the Project name first and Coordinator
  as the responding Bot. The header opens Project settings. In a direct
  Bot chat, show the Bot name and its settings. Omit the Session picker,
  new Session button and separate conversation list in both cases.
- **Switch.** Preserve drafts, scroll position and unread state separately
  for each Main. Selecting a different row changes only the visible
  conversation. A late response updates its original destination.
- **Return.** Search hits, Task details and Board links retain their
  Project and Task IDs. Back returns to the originating conversation and
  position. A missing destination shows an error. Never send its draft
  to another Main.

## Working from chat

Keep the discussion, the request and its result together. For a short
assignment, show the child report inline. For tracked work, insert one
Task card keyed by the Task ID. Show the title, Assignee, state and next
required action. Update the card in place. Keep tool output and the
execution transcript behind details.

Selecting a Task opens its existing detail view. Show the Project and
Assignee beside the title. The Owner can inspect evidence, answer a
question, give an instruction or review the result there. An answer uses
the current question ID. A tool approval opens the original request.
Reading a card or replying to a general message cannot grant approval.

If two Tasks could match "also check Windows", offer their titles and
keys. A reply on a card already identifies its Task. Use the Owner's
explicit Task action for a change that requires Owner authority.
Keep the current conversation open when the Owner dismisses the choice.

## Component ownership

Reuse the [Web components](../../apps/web/src/components/) and the
[Task detail route](../../apps/web/src/routes/task-detail.tsx).

| Area                                                | Responsibility                                                                                                           | Source of state                                            |
| --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------- |
| Shell, Sidebar and BotLayout                        | Resolve the selected Bot or Project to its Main. Highlight one destination.                                              | Route identity and the server's Bot and Session IDs        |
| Transcript and Composer                             | Render one chat. Store drafts by destination. Send to the resolved Main.                                                 | Session history, input receipts and local draft            |
| WorkProvider, TaskCard and TaskDetailPane           | Show the same Task in chat and on Board. Refresh the record after a stream gap.                                          | Task ID, current status, actions and Timeline from control |
| QuickAddTask, AutomationDialog and workdir controls | Carry the Project from the entry point. Keep Bot selection for assignments and schedules. Select a directory separately. | Form draft and validated server references                 |

Keep historical Sessions and execution details reachable from search
and linked records. Opening a trace does not replace Main. The design
requires no second chat implementation or Project-specific Task list.
