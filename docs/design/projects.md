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

## Bot and Project

A **Bot** defines how to work. A **Project** defines what the work is for.
A **Main Session** is the one conversation the Owner returns to for that
Bot or Project. These examples use the same chat controls.

| Open        | Who answers        | Which conversation resumes           |
| ----------- | ------------------ | ------------------------------------ |
| Coordinator | The built-in Bot   | Its own Main for general work        |
| Cherry      | Coordinator        | Cherry's Main with Cherry context    |
| Coder       | The specialist Bot | Coder's own Main for direct requests |

**Coordinator** is the built-in Bot responsible for every Project. Use the
[existing default Bot](../dev/bots.md#bots-and-http-api). Set up its model
once. With that model available, the Owner can start work without a custom
Bot. Coordinator can answer, do the work itself or ask another Bot for help.

Create a **Project** with a name. Add instructions, reference material or
a workdir when useful. Dex supplies Coordinator and resolves the Project's
Main on first use. The Project has its own history and memory. The Project
uses Coordinator's settings. There is no separate model or lead to select.

Create a **Bot** to reuse a method. For example, Coder holds the development
instructions, model, skills and tool settings. Change this configuration
once for all future work that uses Coder. Creating Coder requires no Project.
A Project can use Coder without a membership step.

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
- **Project and schedule.** Each [Automation](../dev/automations.md#schedule-and-target)
  still belongs to one Bot. It can also carry a Project. Its runs keep that
  context. Reuse the existing scheduler.

Project is the only new business object. Use the existing Session queue,
child reports, Task lifecycle, Timeline and Board. This proposal adds no
group chat, second Task role, separate assignment action or workflow engine.
