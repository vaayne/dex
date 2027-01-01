# Glossary

Use one term for one concept. The mapping below gives the names at the API,
storage, and execution boundaries.

## Core objects

- **Owner**: The person who operates the Dex instance, its Bots, and its paired
  Channels.
- **Bot** answers “Who does the work?” It supplies the model, instructions
  and skills. The same Bot can work in several Projects or in a direct chat.
  Its directory is `<data dir>/agents/<id>/`. A Telegram bot token belongs to a Channel.
- **Project** answers “In what context?” It groups work under a stable ID
  and supplies instructions, memory and an optional default working directory.
  A path alone never assigns work to a Project. The built-in **Coordinator**
  runs a separate **Project Main** Session for each Project. It handles
  planning, delegation and review. Projects need no Bot selection for Main.
- **Task** answers “What must be done?” It records the goal, acceptance
  criteria and an append-only Timeline under a stable key such as `T-42`.
  See [Task responsibilities](#task-responsibilities).
- **Session** tracks one conversation or a specific instance of work.
  It holds the transcript and execution state. Web and Channels share
  **Main**. The Owner can open a separate writable Web Session.
  A **child Session** has a parent, possibly in another Bot. A separate
  Automation Session is read-only and offers a bottom follow-up composer that
  starts a new writable Session.
- **Event**: A fact from an external system. Dex deduplicates it at intake
  and stores it once. See [Event subscriptions and held events](tasks.md#event-subscriptions-and-held-events).
- **Blocked**: A Task has an open question or an active event Monitor. Dex
  derives this label from the current delivery. A timer alone does not block it.
- **Inbox**: Input that a Session must process. `control.sqlite` stores intent
  and receipts in `submissions`. PiG stores queued input in `pi.inbox` documents
  in the `exec_documents` table of the same database. A Task wake is one kind
  of Inbox item.
- **Question**: A decision that a Session needs from the Owner. Dex records
  the Session and the input that caused it in `questions`.
- **Automation**: A schedule that sends a prompt to its own Session
  or a bound Session. A run requires an explicit outcome report.
- **Working directory**: The path (`cwd`) where a Session or Automation runs on its
  Runner. Dex reads local skills and `AGENTS.md` from this directory.

## Task responsibilities

- **Task Owner** reviews evidence, requests changes and accepts the result.
  For a Project Task, this is the Project Main. Outside a Project, Dex uses
  the assigned Bot's Main. The instance **Owner** retains manual control.
- **Executor** is the Bot that runs the **Task Session**. The Board calls it
  the **Assignee** (`assigneeBotId`). Only the current delivery Session can
  submit evidence for review. The Executor gains no acceptance rights from
  the assignment.

Dex records the creator for traceability. Creation grants no authority.
For example, if Coder creates and executes a Task in the Dex Project, Dex
Project Main reviews it. Reassigning that Task changes the Executor and
keeps the same Task Owner. See [Delivery and review](tasks.md#delivery-and-review).

### Proposed terms for Projects

In the [proposed model](../design/projects.md#bot-and-project),
**Dex** is the initial name of the default Bot for direct chat.
**Coordinator** is a separate built-in Bot that runs each Project's
own Main. A **Project** groups related work and supplies optional
context. A Bot has its own home and can work without a Project.
A **workdir** selects a Runner and a directory for execution.

## Views and navigation

- **Bots**: Select a Bot. Its workspace has **Sessions**, **Automations**, and
  Bot **Settings**, with Channels and an Integrations drill-down with MCP,
  Skills, Plugins, and Secrets tabs.
- **Board** (`/board`): The single global workspace across Bots. It shows Tasks,
  **Needs you**, and grouped Automation **Updates**. **Board attention** covers
  active questions, `in_review` and `needs_attention` Tasks, Automations that need a model, held
  events, and unhandled Automation results. Queued Task questions stay in Task
  detail until active. One-way notices stay in transcripts and Channels.
- **Integrations** (`/integrations`): The hub for shared MCP, Skills, Plugins,
  and Secrets. Bot Integrations shows the effective Skills and MCP connections
  for that Bot, lets the Owner select its plugin tools, and shows its Bot
  secret overrides. Integrations lists Events.
- **Settings**: Global General, Providers, Runners, and About pages.

## Session features

- **Monitor**: A bounded scheduled prompt or script check that wakes its own
  Session. It does not add a Board attention item.
- **Process**: A supervised background shell command managed with `process_*`.
  It can wake its Session on exit or output. Session cancellation stops it.
  Main foreground Stop does not.
- **Attachment**: A file or image the Owner sends to a Session.
- **Artifact**: A stable, versioned file deliverable that Dex manages in one
  place for all Bots. It has an ID, a name, and immutable numbered **Versions**.
  Each Version records the Bot and Session that published it. `artifact_publish`
  adds a Version, and `notify_user` attaches one published Version by
  `artifactId` and `version`. A queued channel delivery keeps its own immutable
  byte snapshot.

## Setup and connections

- **Runner**: A machine where tools and commands execute. **Local** uses the
  control host. A **Machine** uses SSH or an Outbound connection from
  `dex-agent`.
  Each Runner has a **Bot workspace**, the default directory of the
  Bot on that Runner.
- **Location model**: A workdir pairs a Runner and a directory. A Session can override both. The
  model can change without a change to the workdir. An OAR provider selects
  the Runner for the CLI. If the CLI runs on a different Runner, it uses the
  Dex MCP bridge to access the workdir. `runner_read`, `runner_write`,
  `runner_edit`, and `runner_bash` work in the workdir when `runnerId` is
  omitted. With `runnerId`, they work on that Runner, and a relative path
  starts in the Bot workspace of that Runner.
- **Secrets**: Shared or Bot-level Vault entries and 1Password configuration.
  Dex decrypts Vault references on the control host. The Runner's `op` tool
  resolves 1Password references. See [Security](architecture.md#security).
- **Skills**: Reusable instructions and scripts from global, Bot, and working directory
  `.agents/skills/` directories.
- **Skill catalog**: Searchable listings from Claude Plugins. An install opens
  a new Web Session so the Owner can follow the Bot's source review and import.
- **Channel**: An Owner chat entry point such as Telegram, WeChat, or Feishu /
  Lark. It sends Owner-authorized input and receives replies.
- **MCP Server**: An outbound tool server. Dex and Bot declarations live in
  `control.sqlite` in `mcp_servers` and apply on reload. See
  [Skills and Integrations](skills-and-integrations.md#mcp-declarations).
- **MCP preset**: A curated official remote endpoint with an authentication
  method that the Add dialog fills in.
- **MCP Registry**: The public directory of MCP servers. Dex lists current
  versions and can add compatible Streamable HTTP remotes from the directory.
- **Plugin**: An installable JS package with Events, Tools, or both. The
  Owner installs it in Integrations → Plugins.
- **Event Plugin**: A Plugin that receives external Events through webhooks or polling.
- **Tool Plugin**: A Plugin that exposes operations a Bot can call.
- **Event subscription**: A configuration that collects external Events for one Bot.
  It has its own configuration, credentials, and cursor.
- **Event Session**: A persistent Session for one Event subscription. It triages that
  subscription's batches and reports selected Events to the Bot's Main.
- **Plugin Tool**: A callable operation from a Plugin's Tools module. The
  Owner grants it per Bot. Granted Bots share the module's upstream identity.

## Internal terms

| Term           | Meaning                                                                                                                                  |
| -------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Outbox         | Durable delivery ledger (`outbox_messages`, `outbox_files`). Channel deliveries queue on their peer; Web notices write to channel `web`. |
| Webhook Queue  | Channel-internal buffer for inbound webhooks (`channel_webhook_queue`).                                                                  |
| Native run     | One PiG execution pass. PiG calls it a task. It is separate from a Board Task and an Automation run.                                     |
| Automation run | A business record in `automation_runs`. A skipped run need not start a native run.                                                       |
| Scheduler      | The ticker loop that checks Automations, Monitors, and Dreams.                                                                           |
| Dream          | A hidden Session for periodic memory consolidation.                                                                                      |

## Cross-layer mapping

| Concept                           | Web or tool surface                                        | API, storage, or engine                                                                                                 |
| --------------------------------- | ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| Bot                               | Bots; `bot_*`                                              | `/api/bots/*`, `bots`, `internal/bot`                                                                                   |
| Session                           | Sessions; `session_*`                                      | `/api/bots/{id}/sessions/*`, `sessions`, `internal/session`                                                             |
| Child result                      | Result mark                                                | `child` submission, `dex.session_result` native entry                                                                   |
| Monitor or Process wake           | Wake mark; `monitor_*`, `process_*`                        | `wake` submission, `dex.wake` native entry; `monitors` (kind `command`)                                                 |
| Task wake                         | Task wake mark                                             | `task` submission, `dex.task_wake` native entry                                                                         |
| Automation                        | Automations; `automation_*`                                | `/api/bots/{id}/automations/*`, `automations`, `automation_runs`, `internal/automation`                                 |
| Task                              | `/board/$taskKey`; `task_*`                                | `/api/tasks/*`, `tasks` and related tables, `internal/task`                                                             |
| Event                             | `/board`; held events                                      | `/api/events/held`, `events`, `event_receipts`, `event_holds`, `internal/event`                                         |
| Board attention                   | `/board`; Needs you and Updates                            | `/api/board/attention`, `/api/events/held`; `questions`, `event_holds`                                                  |
| Automation result                 | Board Updates; Automation Session `/b/$botId/s/$sessionId` | `/api/automations/results*`                                                                                             |
| Project workdir                   | Project settings                                           | `workdir.runnerId`, `workdir.path`, `projects.workdir`                                                                  |
| Runner                            | Runners; `runner_list`                                     | `/api/settings/runners`, `/api/bots/{id}/runners`, `runners`, `runner_id`, Outbound `runner_pairing`, `internal/runner` |
| Runner change in copied history   | Runner boundary                                            | `dex.runner` entry; `boundary: "runner"` in the transcript                                                              |
| Secrets                           | Integrations → Secrets; `secret_list`                      | Vault APIs, `vault_entries`, `/api/settings/onepassword`, `internal/vault`                                              |
| Skills                            | Bot Skills; `skill_*`                                      | `/api/bots/{id}/integrations`, `internal/engine/skills.go`                                                              |
| Channel, MCP Server               | Integrations; `mcp_server_*` and Owner channel tools       | Channel APIs, `/api/bots/{id}/integrations*`, `mcp_servers`                                                             |
| Plugin, Plugin Tool               | Integrations → Plugins, Bot Integrations                   | `/api/settings/plugins`, `plugins`, `bot_plugin_tools`, `internal/pluginhost`                                           |
| Event subscription, Event Session | Plugin subscription settings                               | `/api/settings/events`, `POST /hooks/events/{id}`, `event_subscriptions`, `event_batches`, `event:<subscriptionId>`     |

**Responsible Session**: The dedicated execution context for one Task generation.
Dex identifies it by `responsibleSessionId`. Historical Session links do not grant delivery rights.
