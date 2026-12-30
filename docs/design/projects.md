# Projects and the built-in Coordinator

> **Target design.** This proposal changes how the Owner starts work.
> The [glossary](../dev/glossary.md) and [architecture](../dev/architecture.md)
> describe the current product.

Open **Cherry** to continue the Cherry conversation. Ask for a fix.
Open **Dex** and ask for another fix. The same Coder can work on both.
Each result returns to the Project that requested it. The Owner can
follow both fixes without selecting Sessions or copying Coder's process.

- [Desktop sidebar, conversations and components](project-navigation.md)
- [System boundaries, Task sequence and acceptance checks](project-architecture.md)
- [Database schema, Artifact metadata and upgrade](project-schema.md)

## Bot and Project

A **Project** groups work. A **Bot** supplies the methods and tools for
that work. The **Owner** is the person who operates Dex.

Dex starts with two permanent records. **Personal** is the default
Project. **Coordinator** is the [built-in Bot](../dev/bots.md#bots-and-http-api)
that runs every Project's Main Session. Personal Main and Coordinator
Main are the same conversation. With a model configured, a new Owner
can start there immediately.

| Open     | Conversation                          | Project for new work |
| -------- | ------------------------------------- | -------------------- |
| Personal | Coordinator's existing Main           | Personal             |
| Cherry   | Cherry's own Main, run by Coordinator | Cherry               |
| Coder    | Coder's own Main                      | Personal             |

Create a Project with a name. Add instructions, reference material or
a workdir when useful. Each Project has separate history and memory.
All Projects use Coordinator's configuration. There is no separate
model or lead to select.

Create a Bot to reuse a method. Define Coder's development process,
model, skills and tool settings once. Any Project can assign work to
Coder. A direct chat with Coder and an assignment from Cherry use
different Sessions.

## Where work belongs

Every Task, Automation and Artifact belongs to exactly one Project.
Work inherits its Project from the request. A direct request to a Bot
uses Personal. A request from Cherry stays in Cherry even if the Owner
switches to a different conversation.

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
- **Project and location.** A workdir pairs a Runner with a directory.
  Changing the workdir keeps the Project. A Project can have no repository.
  Existing directory selections remain paths.
- **Project and schedule.** A bound [Automation](../dev/automations.md#schedule-and-target)
  needs a Session of its own Bot in the same Project. A run cannot rely
  on the Project currently open in the client.

Project is the only new business object. Use the existing Session queue,
child reports, Task lifecycle, Timeline and Board. This proposal adds no
group chat, second Task role, separate assignment action or workflow engine.
