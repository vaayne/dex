# Projects and Task delegation

> **Target design.** This document defines the terms and behavior for future
> work. The [glossary](../dev/glossary.md) and [architecture](../dev/architecture.md)
> describe Dex as it runs today.

The Owner uses the same Bot, Coder, to develop two products. Each product
has its own requirements, repositories and rules. The Owner defines the
development process once in Coder. Other Bots can delegate a change to
Coder and review the result without directing each step.

## Design guide

| Question                                | Reference                                                                                                                                                                                    |
| --------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Which terms and responsibilities apply? | [Bot and Project](#bot-and-project) and [Task delegation](#delegate-a-task)                                                                                                                  |
| Where does the Owner find work?         | [Sidebar and tablet](project-navigation.md#desktop-and-tablet) and [phone home](project-navigation.md#phone-home)                                                                            |
| Which component owns state?             | [Component ownership](project-navigation.md#component-ownership) and [Back and recovery](project-navigation.md#navigation-and-failure-checks)                                                |
| How does Dex enforce the design?        | [System boundaries](project-architecture.md), [delivery sequence](project-architecture.md#one-delegated-delivery) and [implementation checks](project-architecture.md#implementation-checks) |

Read the two companion documents as one proposal. The domain model defines
identity and authority. The navigation document defines the user actions.
The architecture document defines where Dex checks those actions.

## Bot and Project

A **Bot** is an assistant that can act. A **Project** groups related work
and supplies its context. A Bot can work on many Projects. Several Bots
can work on the same Project through separate Sessions.

- A Bot has an identity, instructions, models, skills, tool access and a
  default workdir. Keep reusable methods in the Bot's instructions and
  skills. A Bot can implement one change and review another.
- A Project has a stable identity and a name. It can supply instructions,
  shared knowledge, workdirs and execution constraints. A research Project
  needs only a name. A Project has no designated lead, member list, model
  settings or Main Session.
- A **Runner** is a machine. A **workdir** pairs a Runner with a directory
  (`cwd`). Two checkouts on different machines can belong to one Project.
  A new worktree changes the workdir and keeps the Project identity.

In the current [directory picker](../dev/skills-and-integrations.md),
“Project” means a directory. Keep the existing path fields and recent
directory lists as paths. Leave existing work without a Project until the
Owner selects one. Never infer a Project from a Bot name or a path.

## Three ways to work

Each item has a Bot and can refer to **one Project or none**.

| Item       | Purpose                                        | Bot and Project                                                                        |
| ---------- | ---------------------------------------------- | -------------------------------------------------------------------------------------- |
| Session    | Keep a conversation and its execution context. | One Bot runs the Session. Start a separate conversation to change Projects.            |
| Task       | Track an outcome against acceptance criteria.  | One Bot manages the Task. It can delegate delivery to another Bot in the same Project. |
| Automation | Run a prompt on a schedule.                    | One Bot runs the schedule. Each run uses the Project of the Automation.                |

Keep Main available for general work. The Owner can start a Project Task
from Main without moving the conversation into the Project. A child Session
inherits its parent's Project. A child can use a different workdir if
the Project permits it.

An Automation can use its own Session or a compatible Session of its Bot.
A bound Session must match the Project, including the case where both have
no Project. Check the binding when the Owner saves it and before each run.
If it no longer matches, report the conflict and skip the run.

Bot and Project views show the same records. Board can filter by Project.
Opening an Automation from either view shows the same schedule and run
history. Session types describe how work starts. The Owner need only choose
to start a conversation, create a Task or schedule an Automation.

## Delegate a Task

The **Owner** is the person who operates Dex. Two Bot responsibilities apply
to each Task.

- The **Assignee** manages the goal, scope and acceptance criteria. Its Main
  receives questions, progress alerts and review requests.
- The **Executor** runs the delivery process in its Task Session. The
  Assignee executes the Task by default. **Delegate** selects a different
  Executor and keeps the Assignee.

For example, the Owner asks the Editor Bot to fix PDF export in the Reports
Project. The Editor Bot delegates the Task to Coder.

1. Editor records the goal and acceptance criteria on one Task. Board
   shows Reports as the Project, Editor as Assignee and Coder as Executor.
2. Dex starts the Task Session under Coder. Coder uses its own instructions
   and model settings with the Reports context. Coder chooses the checks
   and can ask child Sessions to implement or review the change.
3. Children report to Coder. Only the current Task Session can submit
   evidence for review (`in_review`). Dex wakes Editor's Main.
4. Editor requests a correction on the same Timeline. The same Coder
   Session resumes with its previous work. Editor's Main or the Owner can
   accept the result (`done`).

Use [child delegation](../dev/sessions.md#cross-bot-sessions) for one step.
The parent still directs the work. Use Task delegation for the whole
delivery. Reassign the Task only to change who manages and accepts it.

### Routing and recovery

Keep one Task key, one Timeline and at most one active Task Session.
The [control database](../dev/architecture.md#data-ownership) holds the
business records. The engine runs the selected Session. These names describe
the relationships. They do not specify an API or a migration.

| Relationship                        | Meaning                                                                                                |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `projectId`                         | Optional Project reference on a Session, Task or Automation. The Task Session uses the Task's Project. |
| `assigneeBotId` and `executorBotId` | The Assignee and an optional Executor. If the Executor is omitted, the Assignee runs delivery.         |
| `responsibleSessionId`              | The active Task Session under the Executor. An older Session link gives no authority.                  |

Preserve the [Task lifecycle](../dev/tasks.md#delivery-and-review).

- Route instructions, monitors, stop requests and the link to the active
  Session using its actual Bot and Session ID. Keep review and escalation
  with the Assignee's Main. Recheck access to attachments across Bots.
- Bind each submission to the current delivery generation. After a restart,
  recover the same binding. When delivery stops or changes hands, invalidate
  the old binding. A late result cannot submit the new delivery for review.
- Existing Tasks keep their Assignee and delivery behavior. Delegation
  also works without a Project.

## Context and authority

Keep Owner preferences in shared memory and professional experience in Bot
memory. Load relevant Project knowledge from the existing
[memory repository](../dev/bots.md#memory). Keep repository rules and skills
in their [existing locations](../dev/skills-and-integrations.md). Keep
acceptance criteria and evidence on the Task. Treat memory as context.
It cannot grant permissions.

A default workdir is a preference. A Runner restriction is a limit.
For example, a Project can require all execution on one machine. Check
the workdir Runner, the [CLI provider Runner](../dev/sessions.md#oar-cli-providers)
and explicit tool targets. Apply the same limits to children, retries and
scheduled runs. If Dex cannot satisfy the limit, report the reason and
do not run elsewhere.

Project selection and delegation grant no additional tool or credential
access. A Project is not a security sandbox. Task acceptance grants no
permission to merge, publish or deploy.

## Scope

Keep one Bot per Session. This design adds no group chat, Project inbox,
Bot role types, workflow engine or separate memory service. The proposed
screen layouts describe navigation and interaction. Final styling, public
API names, physical schema and rollout remain open.
