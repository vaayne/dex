# Projects and the built-in Coordinator

> **Target design.** This proposal changes how the Owner starts work.
> The [glossary](../dev/glossary.md) and [architecture](../dev/architecture.md)
> describe the current product.

Start a direct chat with **Dex**. No Project is required. When two
products need the same development process, create the **Cherry** and
**Dex** Projects. Assign a fix in each to **Coder**. Each result returns
to the conversation that requested it. The Owner can follow both fixes
without selecting Sessions or copying Coder's process.

- [Desktop sidebar, conversations and components](project-navigation.md)
- [System boundaries, Task sequence and acceptance checks](project-architecture.md)
- [Database schema, Artifact metadata and upgrade](project-schema.md)

## Bot and Project

A **Bot** supplies instructions, a model and tools. Each Bot has a home,
a workspace and a Main Session for direct chat. A Bot can work in many
Projects. It has no Project membership. The **Owner** operates Dex.

A **Project** groups work with a common purpose. Give it a name to start.
Its instructions, reference material and workdir are optional. Each
Project has its own Main Session, history and memory. It needs no model,
team list or dedicated Bot.

### Two built-in Bots

- **Dex** is the initial name of the [default Bot](../dev/bots.md#bots-and-http-api).
  Open its direct chat on first use. Keep the Owner's settings and
  existing Channels. A new Owner can configure a model and start there.
- **Coordinator** runs the Main of every Project. All Projects use this
  one Bot. Its own Bot Main receives its Task reviews. Each Project
  conversation stays separate from that Main and from every other Project.

Open a Bot to use its own instructions. Open a Project to include that
Project's instructions. The two entries can even have the same name.

| Destination                      | Session                     | Instructions                | Project for new work |
| -------------------------------- | --------------------------- | --------------------------- | -------------------- |
| Bots / Dex                       | Dex Main                    | Dex                         | None                 |
| Bots / Coder                     | Coder Main                  | Coder                       | None                 |
| Projects / Dex                   | Dex Project Main            | Coordinator and Dex Project | Dex                  |
| Work assigned to Coder in Cherry | Coder child or Task Session | Coder and Cherry            | Cherry               |

Set up Coder's skills and development process once. Assignments can use
them without changing Coder's direct conversation or its home.

## Where work belongs

A Task, Automation or Artifact can have one Project or none. Use the
Project of the request even if the Owner changes the active page. Work
created in direct chat stays outside Projects. Find it in the global
views or filter by Bot. **No project** is a filter. It has no record,
instructions, directory or Main Session.

| Item       | What the Project keeps        | What the Bot does                                               |
| ---------- | ----------------------------- | --------------------------------------------------------------- |
| Task       | Goal, Timeline and result     | The Assignee delivers the work. Reassignment keeps the Project. |
| Automation | Schedule and run history      | One Bot runs the schedule in that Project.                      |
| Artifact   | The file and all its Versions | Each Version records its publisher and source Session.          |

For example, a Cherry Automation can publish a report directly or open
a Task for Coder. Both stay in Cherry. If Designer adds a second Version
of that report, the report still belongs to Cherry. The first Version
still credits the original Bot. An Artifact can also come directly from
a conversation.

## How Coordinator handles a request

Use the smallest existing mechanism that fits the request.

| Request in Cherry              | Action                                                                        | Where the result goes                         |
| ------------------------------ | ----------------------------------------------------------------------------- | --------------------------------------------- |
| Explain an export option       | Answer in Cherry Main                                                         | The same conversation                         |
| Ask Coder to inspect one error | Start a [child Session](../dev/sessions.md#cross-bot-sessions) under Coder    | Its direct parent in Cherry                   |
| Fix export and submit evidence | Create one [Task](../dev/tasks.md#delivery-and-review) with Coder as Assignee | The Task Timeline and its card in Cherry Main |

The Owner can name Coder in a message, for example, "Ask Coder to fix
PDF export." This selects Coder for that work. The Owner stays in Cherry.
If Coder is unavailable, explain why and let the Owner choose how to
proceed. Coordinator can take the Task itself when it needs no specialist.

### One Project, one Task, one Assignee

1. In Cherry Main the Owner asks Coordinator to fix PDF export. Coordinator
   records the goal and acceptance criteria. It uses `task_new` with Coder's
   `assigneeBotId` and `in_progress`. Dex takes the Project from the Session.
2. Dex starts a Task Session under Coder. Coder follows its own development
   process with Cherry's context. The Owner can continue talking in Cherry
   while the work runs.
3. Coder submits evidence on the same Task. Dex wakes Coder's Main for
   review. Cherry Main shows the current state and the link to that evidence.
4. The Owner can request a correction or accept from the Task in Cherry.
   The same actions are available on Board. A correction resumes the current
   delivery. Acceptance updates both views.

If the Owner reassigns the Task, the new Assignee takes over delivery
and review. Coordinator remains responsible for Cherry.
[Existing review rules](../dev/tasks.md#session-admission-and-access)
apply. Only the Owner or the Assignee's Bot Main can accept a Task.
Seeing progress in a Project gives Coordinator no extra authority.

## What stays separate

- **Conversation and delivery.** Open a Bot or Project to talk. Inspect
  a child or Task Session through the work it belongs to. Background work
  can run in parallel without adding chat destinations.
- **Knowledge and methods.** Keep Cherry decisions in Cherry. Keep
  Coder's reusable process in Coder. Never inject another Project's
  conversation into a new assignment.
- **Bot home and workdir.** The Bot keeps its own storage. A workdir
  selects a Runner and directory for work. Setting one on Cherry never
  changes the home of Coder or Coordinator. Projects can work without
  a fixed directory. This version has no repository binding.
- **Project and schedule.** A bound [Automation](../dev/automations.md#schedule-and-target)
  needs a Session of its own Bot in the same Project. A run cannot rely
  on the Project currently open in the client.

Project is the only new business object. Use the existing Session queue,
child reports, Task lifecycle, Timeline and Board. This proposal adds no
group chat, second Task role, separate assignment action or workflow engine.
