# Project navigation and components

> **Target design for review.** Use the [domain terms](projects-and-task-delegation.md)
> and the [system contract](project-architecture.md). The [Web contract](../dev/web.md#workspace-navigation)
> describes the current phone home and sidebar.

An Owner who left a Task with Coder should be able to find it by topic,
by Project or by the Bot doing the work. Each path opens the same Task.
The Owner does not need to remember which Bot sent the last update.

![The desktop sidebar and phone title select the same Reports Project](../assets/project-navigation.png)

[Layout source](../assets/src/project-navigation.html). The figure shows
placement and reading order. Use [Dex design tokens](../../DESIGN.md)
for type, color and controls.

## Destinations and scope

**Home** shows recent work across Bots. A **Project** opens Home with
one Project selected. **Board** organizes work by delivery state. A **Bot**
opens its Main conversation. Selecting a Project never sends a message,
selects a model or starts a Session.

| Entry   | First view                                                      | Create                                                      |
| ------- | --------------------------------------------------------------- | ----------------------------------------------------------- |
| Home    | Recent work across all Projects, including work with no Project | Pick a Bot. Project starts empty.                           |
| Project | The same list for one Project, with its name in the title       | Keep the Project. Pick a Bot.                               |
| Bot     | The Bot's Main conversation                                     | Keep the Bot. A separate Session can select a Project.      |
| Board   | Existing attention and delivery groups                          | Keep explicit Bot and Project filters as editable defaults. |

Offer separate choices for **All Projects** and **No Project**. The first
removes the filter. The second matches only work without a Project. A missing or
inaccessible Project must never turn a scoped request into an unfiltered one.
Keep the selected Project visible when following its Board or Automations
link. Return to Home to clear the scope. Opening a Bot's Main leaves the
Project view. Back restores it.

## Desktop and tablet

Use one left sidebar. Keep the existing [sidebar dimensions](../../apps/web/src/components/sidebar.tsx)
and display rules. Its order, from top to bottom, is fixed.

1. **Search** opens global search. Group hits by Project, Bot, work and
   workspace destination. Show the Project beside work with similar titles.
2. **Workspace** contains Home, Board, Artifacts, Automations and Integrations.
   Board owns the global attention count when the work rail is closed.
3. **Projects** has a New Project action. Each row has a folder icon and
   name. Sort by name with a stable ID tie break. Keep the order stable when
   work updates. Highlight only the selected Project. A name collision with
   a Bot is valid.
4. **Bots** keeps existing Bot order, avatars, Main activity and New Bot.
   A delegated Task must not turn on the Executor's Main activity indicator.
5. **Footer** keeps quota, workspace switching where available and Settings.
   The lists scroll above the footer. Both lists collapse independently.

Keep Sessions, Task trees and schedules out of the sidebar. The center
shows the scoped list. When the existing chat rail fits, it can keep the
list beside an open conversation. Use one list instance per visible
surface. Do not add a second Project inspector beside the rail.

- **1024 px and wider**. Dock the resizable sidebar. Keep the existing
  180–380 px range and 260 px default. Use the existing rail only when
  at least 840 px remains beside the sidebar. Otherwise open work in a drawer.
- **640–1023 px**. Open the same sidebar as a drawer. Choosing a destination
  closes it. Escape or Back restores focus to the opener.
- **Below 640 px**. Use the phone layout. Crossing a breakpoint preserves
  the selected record, draft, query and scroll anchor. Dismiss obsolete
  overlays. Never create an extra history entry on resize.

The Project title menu opens Project settings. Start with name, instructions,
workdirs and Runner limits. New Project requires only a name. Show an empty
Project with a Create action. Keep the Bot and model pickers out of Project
settings. A projectless workspace still has a usable Home.

## Phone home

The first screen is a list of work. Keep the four workspace destinations
and direct access to Bot Main in the navigation sheet. This replaces the
current grid on the proposed phone home. Keep the existing global
destinations available on every platform.

1. **Header**. Use a 56 px bar below the safe area. The leading button opens
   the same destinations as the sidebar. Center the scope title independently
   of the two buttons. Tap the title to select All Projects, No Project or
   one Project. The trailing compose button opens New conversation, New Task
   and New Automation. Replace the sheet content for the next step.
2. **Search**. Put one search field under the title. It searches the selected
   scope and filter, including older work. Clearing the query retains both.
   Use global search in the navigation sheet to find a Bot or destination.
3. **List**. Use continuous rows, a 40 px Bot avatar, 16 px side insets and a
   hairline that starts at the text. Show topic and time first, then Project
   and Bot, then one line of useful content. Omit the repeated Project in a
   scoped list. Show the actual question or needed action instead of a tool
   log. Reserve a text label and marker for exceptions. Use the full row as
   the primary target.
4. **Filter bar**. Float All, Needs you, Chats, Tasks and Automations above
   the bottom safe area. Select one at a time. The bar filters the current
   list. It has no independent navigation stacks. Only Needs you has a count.
   Remove the bar in details and while the keyboard is open. Preserve the
   selected filter and reserve scroll space for the last row.

Keep targets at least 44 × 44 px. At large text sizes let the bar scroll
horizontally and reveal the selected item. Allow rows to grow. Keep the
action label readable before truncating the preview. Use the existing
warm surfaces, primary selection, Bot avatars and status semantics in light
and dark modes. Honor reduced motion. Use a solid surface when transparency
would reduce contrast.

## Which rows appear

Home uses one root per work item. All mixes the three kinds below. Needs
you selects roots with an unresolved action. The count uses that same set
before pagination. Show the count for the selected scope even when a
different kind is selected. Reading an item cannot resolve a question,
accept a review or dismiss a failure.

| Root       | Include                                                                      | Tap                                                                |
| ---------- | ---------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| Chat       | A standalone Session or an active Main conversation with relevant activity   | Open the exact Bot and Session.                                    |
| Task       | Its delivery Session, child reports and linked Automation results            | Open Task detail. Offer Open Session there when a delivery exists. |
| Automation | The latest independent run per schedule, with any unresolved failure visible | Open the indicated run. Offer schedule settings from there.        |

A child or a Task delivery never gets a second top-level row. Use the
effective Executor's avatar for a Task. Show the Assignee and Executor
together in detail only when they differ. Keep the source of an Automation
result visible. An older unresolved run takes precedence over a newer
successful preview. The schedule list still shows schedules with no runs.

Sort pinned roots first, then newest meaningful activity, then stable key.
A new message, submitted result or change of status can move a row.
Token and tool events update the existing row in place. While the Owner
reads older work, keep the visible anchor and offer a return to new activity.

## Component ownership

Names below refer to [current Web components](../../apps/web/src/components/)
or describe a proposed responsibility. They do not require a new component
library. Use the [shared Web rules](../../apps/web/AGENTS.md).

| Composition                              | Responsibility                                                                                               | State owner                                                                     |
| ---------------------------------------- | ------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------- |
| Shell, Sidebar, BotsPage                 | Share destination definitions and Project and Bot rows across sidebar, drawer and phone sheet.               | Router owns destination and scope. The shell owns open overlays and focus.      |
| Project picker, WorkdirRow, WorkdirPanel | Select a Project by ID. Select an allowed Runner and directory separately.                                   | The creation form owns pending choices. The server validates effective choices. |
| WorkProvider, SessionRail, Home          | Share root identity, unread state, action count and destinations. Adapt density and placement.               | The work query owns results. The URL or route state owns the query and filter.  |
| QuickAddTask, TaskDetailPane, TaskCard   | Share Assignee, optional Executor, Project and delivery links. Delegate and Reassign have different effects. | Task detail and Timeline come from one Task key.                                |

- **New conversation** opens a separate Session with the chosen Bot.
  Confirm the Project before the first message. Changing the workdir keeps
  the Project. Changing the Project starts a separate conversation.
- **New Task** shows title and Assignee first. Delegate reveals Executor.
  Hide duplicate identity when both Bots match. During review show the
  result and evidence before the Timeline. Request changes resumes the
  same delivery. The Executor never receives an Accept action by delegation.
- **New Automation** reuses AutomationDialog. Validate the selected Bot
  and Project against any bound Session. Explain a mismatch inline and
  preserve the draft. Do not silently switch the target.
- **Existing Chat** reuses the transcript and composer. Keep child progress
  inside its parent. Preserve the Task context bar and link to its Timeline.
  Platform shells own native Back, insets and safe-area behavior.

### A Task seen from two places

1. Open Reports, filter to Tasks and select Fix PDF export. The header
   identifies Reports. The Task names Editor as Assignee and Coder as
   Executor. The Timeline and evidence belong to this single Task.
2. Open Session. The conversation belongs to Coder. Its Task context bar
   links back to the same Task key. A review child stays inside the
   delivery, even when a third Bot performs the review.
3. Back returns to Task detail. Back again restores Reports, Tasks
   and the row that opened it. Search for this Task from Board. The
   same result, Timeline and available actions must appear.

## Navigation and failure checks

Keep current Task links at `/board/$taskKey` and Session links at
`/b/$botId/s/$sessionId`. Open Session uses the delivery Bot. A direct
link loads the record's own Project. Back closes one overlay first, then
returns to the previous record or list. Restore scope, filter, query,
selected row and scroll offset. With no history, return to the record's
Project or to Home. Do not rewrite the Bot's Main to follow the last filter.

- A cold load uses the shared skeleton. On refresh retain matching rows.
  Clear the old results immediately when changing scope. Ignore late
  responses from the previous scope.
- Distinguish an empty Project from a filter with no matches. Offer Create
  in the first case and Clear filters in the second. Keep the selected
  Project when clearing filters.
- Show the affected Runner and a Retry action if work cannot start.
  Keep unrelated work usable. If access is lost, hide protected previews
  and prevent new actions. Keep an explicit way back to Home.
- Check a long mixed-language title, a large action count, dark mode,
  keyboard focus and 200% text. At 390 px verify the last row above the
  filter bar. At 640 px check drawer dismissal. At 1280 px check the
  docked sidebar, rail threshold and independent scrolling.
