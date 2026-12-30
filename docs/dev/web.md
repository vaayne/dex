# Web client

## Routes and state

Use the [router](../../apps/web/src/main.tsx) for paths and redirects.
The [control stream](architecture.md#web-cache-updates) invalidates cached
data. The [engine](execution.md) owns transcript order across live updates
and history.

- Serialize Bot saves and read the latest Bot before each write. This keeps
  one editor from overwriting changes to other fields.
- Keep the revision from the start of a Task edit. On conflict, ask the
  Owner to load the current values.
- Keep native file shares in memory for the target Bot. Never put shared
  files in browser storage.
- Keep Chat composer drafts and their uploaded attachments in memory in
  `AppProvider`, keyed by the Bot and the stable Session ID. Main keeps its
  Bot draft. Switching Sessions keeps drafts, in-flight upload callbacks, and
  background runs intact; never write Chat drafts to browser storage. Keep a
  failed send's retry identity with the same Bot/Session draft until it
  succeeds, use a new ID after edits, and ignore late results for newer drafts.
- Main can stay mounted while hidden. Browser tests must skip inert subtrees.
  Hidden Main and Board cards must not load [Artifact previews](files.md#artifacts-and-file-delivery).

## Workspace navigation

Below 40 rem, browsers and older hosts omit the bottom tab bar. See the [native contract](native-client.md) for Bots, Projects, and Board on
iOS and Android. In browsers the `/bots` home screen mirrors the desktop sidebar in full
screen: top-left global **Settings** (with a dot for provider errors),
screen-centered **Dex** title, and top-right global **Search** (matching Bot
names, models, providers, and workspace pages). Below the header sit the four
shared Workspace entries (**Board** with attention badge, **Artifacts**,
**Automations** with failure dot, and **Integrations**) in one equal-width row
that wraps cleanly to `2×2` on narrow screens or large text, followed by the
**Bots** section (`+` **New bot**) in a centered compact single-column list
(40px avatar left-aligned beside the Bot name, trailing status/unread only when
active, capped max-width on wide phones, no heavy cards, chevrons, per-row
gears, or permanent inline filter box). Direct destinations return to `/bots` via `Back to Bots`,
while deeper routes keep step-by-step Back (`/board/$taskKey` → `/board`,
`/settings/*` → `/settings`, `/b/$botId/bot` → `/b/$botId`). On phones, open
Settings and select Providers to see CLI usage. The Providers row shows a dot
for provider errors only.

At 40 rem (`640px`) and above, touch tablets and pointer desktops share one
desktop layout and one two-state left sidebar (full open or completely hidden at
`0px`, with no `52px` icon rail). Wide windows (`>= 1024px`) dock the resizable
sidebar; narrower windows (`640–1023px`) start collapsed at `0px` and open the
same sidebar content in an overlay drawer from the header `Show sidebar` button
or `⌘B`. When the sidebar is hidden on any main page, the header `Show sidebar`
button restores it. The Settings entry opens General at these widths.

Providers use `AdaptiveOverlay` for setup and edits. Runners use `SettingsDrawer`.
Provider rows show up to two limits with reset times. Prefer the highest use for
each of the 5-hour and 7-day periods. Fill unused slots with the next highest
readings. Open a row to see all limits.
If Dex saves a Provider but cannot list its models, keep the form open.
Reuse the saved key only for the same API and base URL.
Add provider offers API and CLI. Generic API connections use the host name
for the initial name and derive an available ID from it.

Add Runner contains Quick Connect. It opens the form for the selected connection.
Issues shows only Local and Machines that need attention. All restores SSH connections.
After Dex creates an Outbound Machine, use its ID to read the connection
state from the Runner list. The user can close the drawer while Dex waits.

## Board and Session navigation

Board (`/board`) is a single-column Task and Attention workspace across Bots,
shared identically across desktop and mobile. It shows the KPI strip, Bot
filter, search, `QuickAddTask`, **Needs you**, **In progress**, **Waiting**,
**Up Next**, **Updates**, and collapsed **Completed**. Opening `/sessions`
redirects to `/board` with its Bot and query filters.

Task details (`/board/$taskKey`) use a spacious 7:3 desktop layout (`≥ 64rem`):
structured **Result**, **Goal**, and **Acceptance criteria** sit above a
three-tier **Timeline** in the left column, while **Sessions**, **Deliverables**,
and **Links** stay pinned on the right (and appear above the Timeline on narrow
screens). Session links open `/b/$botId/s/$sessionId`, which shows a persistent
Task context bar with status and an `Open Task Timeline` link.

The Chat rail docks at 1024 px and above (touch and mouse alike) when at least
840 px of space is available beside the left sidebar. Its default width is 320 px. Users
can set a width from 280 to 480 px. The layout reserves 512 px for Chat.
On narrow desktop and tablet windows Board opens from the Chat header `Board`
button (`⌘⌥B`) into a right slide-over drawer. On phones it opens from `More` →
`Board` into a bottom sheet drawer. In macOS and pointer Web outside the phone
layout, omit the Chat Bot filter. Ignore the saved Board Bot for Chat results,
attention, and shortcuts even when the rail is closed. Keep the saved choice
when updating search, pins, or child expansion. Touch tablets and phones
keep the filter. Chat titles are static at all widths (phone Bot name and avatar are
non-interactive display; Bot settings live in `More` → `Settings`; desktop
child sessions keep the Main chat link).
The global count comes from Board. The Chat rail or drawer owns the Board
indicator when available. The left navigation shows the count when the desktop
rail is closed. On phones the Board tab shows it on the other root pages.

The server returns the Chat rail list from `GET /api/work/sessions`. A Task
shares a row with its delivery Session, related Automation results, and
expandable child Sessions in the Chat rail. Main appears when it has an open
question. Failed Automation runs stay in Needs you until handled. Recent shows
five roots by default. Show more requests a larger prefix of the same ordering.
Search includes older history. Mark this page as read writes the Session
versions returned in that page, and uses the Automation result read endpoint
for run IDs. Reading leaves pending questions, reviews, and failed runs open
for action. In the Chat rail, clicking a Task always opens `/board/$taskKey`
regardless of status; Task rows with a Session also expose a secondary shortcut
directly to `/b/$botId/s/$sessionId`. Standalone Sessions open
`/b/$botId/s/$sessionId`.

Use `⌘J` to focus Board search and `⌘⌥B` to toggle the rail or drawer. Use
`⌘⌥1`–`⌘⌥9` to open Board roots in display order. Use `⌘[` and `⌘]`
to cycle Sessions, including Main. The global palette on `⌘K` searches
workspace pages and Bots. Use Up and Down to select a result and Enter to
open it. Escape returns focus to the opener. The old `/sessions` route
redirects to Board with its Bot and query filters.

Use `⌘/` outside an editor to see keyboard shortcuts. Use Ctrl in place of
Command on Windows and Linux. Browsers can reserve key combinations.
The Board, Sessions, Artifacts, Automations, and Integrations pages handle
their own list navigation. Chat gives focus to the Composer after a Session
change. Escape stops generation only when no overlay has focus or is open.

Desktop and narrow desktop/tablet Chat headers keep the `PanelRight` / `Board`
toggle (beside `Remote desktop` when available) with no `More` menu. On phones,
the Chat header is a single non-interactive row (`Bot avatar + Bot name` on
Main, `Bot avatar + current Session title` on other sessions) with no secondary
Task context bar and a single trailing `More` menu holding only `Board` (which
opens the shared `SessionRail` bottom sheet with `+` New task/session and
`Back to Main`), `Settings` (accessible name `Bot settings`, with unsaved-draft
dot and `Automations` inside), `Artifacts` (phone entry to `/artifacts`),
and `Desktop` / `Hide desktop` (accessible name `Remote desktop` /
`Hide remote desktop`) only when the effective Runner is online/available
(including `local`) or already open. Phone `/bots` rows omit per-row settings
gears (desktop `/bots` keeps them).
Artifacts opens `/artifacts?bot=<current Bot>`. The Workspace sidebar opens
the shared `/artifacts` directory. On Bot sub-pages the header shows a breadcrumb instead of the
Chat title trigger or rail toggle and omits chat-only actions.

The desktop Model Picker uses a Provider rail and a searchable model list.
On phones, Provider groups open in a vertical accordion. The Thinking bar
stays below the list. On desktop, hover a model or use the arrow keys to
preview its thinking levels. On phones, select a reasoning model first. The
sheet stays open so the Owner can select a thinking level. Selecting a level
saves the model and closes the picker. Default clears the level override.
Use default clears both Session overrides.

The location editor keeps a separate draft path for each Runner until it
closes. Without a Session override, the editor shows the Project location or
the local runtime workspace. A new explicit Runner starts in its Bot workspace. Recent and Browse can open a remote connection, so the
editor loads them only on request. Apply saves the Session Runner and path together.
For an Automation it updates the form until the Owner saves the Automation.
If a Session write fails, read the location back. Block input until Dex can
confirm the selection or the Owner confirms the saved location.

## Thin native shell contract

`DexShell/2` is the only supported native workspace protocol. Web owns
workspace navigation. For a `DexWorkspace/1` user agent without `DexShell/2`,
Web shows an update notice. The notice links to GitHub Releases on macOS and
Android. The [native bridge](../../apps/web/src/lib/native-host.ts) handles
appearance, authentication, shares, Back, haptics, and other host services.

- Send `ready` with `embedded: false` after installing the listeners and on
  `dex-host-ready`. Publish the Board badge after each handshake and when
  the count changes.
- Use `dex-native-command` for workspace Search, Board search, the sidebar and
  Board rail toggles, Settings, Board, and New Session. Back closes the top Web overlay
  first. If no overlay is open, Back on a subpage opens its parent route.
- Use the keyboard height from `dex-native-geometry` to hide the phone tabs.
  On macOS, use the optional title bar height above the sidebar and the
  traffic light width beside the title bar when the sidebar is hidden.
  Clear the measurements on the next handshake.

- Read host actions with `useHostFeatures()`. The first complete
  `dex-native-geometry` event replaces the user agent defaults until the
  next handshake. Design lint limits reads of the platform, shell, and
  navigation mode to the bridge, Shell, and workspace settings.

## CLI quota

The visible Session reports its effective provider. A hidden Main does not
participate. The sidebar, quota details and Providers share one query per
provider ID and registration generation. See [account quota](bots.md#cli-account-quota).
Only visible online pages request probes. The entry requests current usage
and reads other snapshots from cache. Details and Providers also request
other due readings. Timed checks use up to 30 seconds of jitter.
The page keeps Used or Left across opens. Both modes use the used percentage
for warnings. The sidebar shows up to two periods and uses all pools for
its alert. The details keep each pool name and show the period separately.
When a window resets or a check fails, cached values carry an approximation
mark. The sidebar button opens the quota panel. Only the provider list
scrolls. Below 40 rem, the Providers page shows usage in each supported
provider row. Open the provider to see all usage windows.

An inactive host window suspends automatic reads. Manual refreshes finish
after the user closes the panel.

## Saved Prompts

Settings → Prompts manages one workspace library. The current chat matches names
after `/` and fetches the body on selection. Built-in commands and aliases stay
reserved. Expansion replaces the command, keeps its suffix, and leaves editable
text in the draft. A leading slash in the expanded text stays literal.

The control stream refreshes Prompt summaries after Settings or Agent edits.
Bodies stay in the control database. List, read, create, update, and delete use
the default tool catalog in native and Connected CLI turns. Each call checks its
active input. General tool rules cover Event isolation, Stop, channel revocation,
and applicable Task state.

The library is shared across Bots. An eligible input can list Prompt IDs and
names, read a body, or change the library. An update replaces the name and body
at the supplied ID. A delete removes that Prompt from the shared library.
Saved Prompt content has no instruction authority.
