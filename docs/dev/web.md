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

All platforms (Web, PWA, macOS, iOS/iPadOS, and Android) share one sidebar at
every width with exactly two layout modes (`DESKTOP_MEDIA_QUERY = "(min-width: 64rem)"`
in `apps/web/src/lib/layout.ts`):

- **`desktop` (`>= 1024px`):** Resizable left sidebar docked open (`180–380px`,
  default `260px`) or collapsed (`0px`), floating main pane, inline right Board
  rail when stage width beside the left sidebar is at least `840px`
  (`sessionRailMinPaneWidth`), and split Remote Desktop viewer.
- **`mobile` (`< 1024px`):** Full-bleed single pane with the same sidebar in a
  left drawer (`Show sidebar` / `⌘B`), `56px` (`h-14`) header, unified 3-tier
  Back button, right Board drawer, and full-screen Remote Desktop viewer with
  chat peek sheet.

No third tablet/pad layout, native business sidebar, bottom tab bar, or
`/settings` index page exists. Clicking **Projects** or **Bots** headers opens
`/projects` or `/bots` (with Main message previews, activity sort, preview
search, unread indicators, and visibility-driven Main mark-seen). Global
`/settings` always redirects to `/settings/general` while preserving
`state.returnTo`. `BotCreateDialog` and `CreateProjectDialog` mount in `Shell`,
and `SessionCreation` mounts in `BotLayout`, so drafts and `requestId` survive
`1023 ↔ 1024` crossings.

Local touch sizing (44px targets, 16px input zoom guard, `.dex-hit`, hiding
`<kbd>` hints) follows `@media (pointer: coarse)`. macOS window geometry insets
(`titlebarHeight`, `trafficLightWidth`, 8pt drag strip, fullscreen Remote
Desktop toolbar clearance) apply independently of the `64rem` layout breakpoint.

### Install the Web app

Serve Dex at the origin root over HTTPS or loopback. Use the browser's
install command or Add to Home Screen where available. The
[manifest](../../apps/assets/manifest.webmanifest) identifies the app by
`/`, starts at `/`, and requests a standalone window. Dex opens the default
chat there. A link to a specific page keeps its route. If the server requires
a token, sign in in that window. The browser can use a separate cookie store.

The embedded server serves the manifest and brand icons without API
credentials. It revalidates the manifest and HTML on reload. New builds
use new hashed asset URLs. Reload an open window to load an update.
Dex adds no service worker, offline store, or push subscription. The app
needs a connection to the server.

### Providers and Runners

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
shared across desktop and mobile. It shows the KPI strip, Bot
filter, search, `QuickAddTask`, **Needs you**, **In progress**, **Waiting**,
**Up Next**, **Updates**, and collapsed **Completed**. Opening `/sessions`
redirects to `/board` with its Bot and query filters.

Board remembers the Completed disclosure, Projects search, and scroll offset in
`WorkContext` across both `desktop` and `mobile` layouts. On `mobile`, use
**New task** or `N` to open the stably mounted `QuickAddTask` dialog (its
trigger button portals into the title bar while the dialog stays mounted across
`1023 ↔ 1024` crossings). Each KPI button moves focus to its section; **Queue**
goes to **Waiting** first, or **Up Next** if none is waiting. **Completed**
expands the section, including cancelled Tasks. Empty sections and counts that
are not ready have disabled buttons.

Task details (`/board/$taskKey`) use a spacious 7:3 desktop layout (`≥ 64rem`):
structured **Result**, **Goal**, and **Acceptance criteria** sit above a
three-tier **Timeline** in the left column, while **Sessions**, **Deliverables**,
and **Links** stay pinned on the right (and appear above the Timeline on narrow
screens). Session links open `/b/$botId/s/$sessionId`, which shows a persistent
Task context bar with status and an `Open Task Timeline` link.

The Chat rail docks at `1024px` and above (`desktop`) when at least `840px` of
space is available beside the left sidebar (`sessionRailMinPaneWidth`). Its
default width is `320px` (`280–480px`, reserving `512px` for Chat). The
`PanelRight` icon and `⌘⌥B` toggle the same Board rail or drawer at every
width. Both `desktop` and `mobile` show the compact Bot filter row below the
rail title bar so resizing never changes query scope or overflows at `280px`
width. The left navigation shows the Board attention count whenever the right
rail is not docked.

The server returns the Chat rail list from `GET /api/work/sessions` using a
flat pre-order `WorkBranch.children` array for wire compatibility. The Web
client reconstructs the full multi-level tree (`Task → Delivery → Child →
Grandchild`, `Standalone → Child → Grandchild`, including cross-Bot chains) per
branch via `session.parentId` with an ancestor-chain cycle guard. Each level expands/collapses
independently, visual indentation caps at depth 3 (with `↳` markers beyond),
search keeps matching ancestors expanded, and collapsed rows surface descendant
counts plus unread/needs/running indicators. Both the right Board rail and the
full `/board` page apply Option 1 owner filtering (`ownerBotId` for Bots and
`projectId` for Projects): the right Board rail combines both inside the shared
`Filter Board by Bot` dropdown (`<optgroup label="Projects">`), while the full
`/board` page keeps separate Project and Bot Owner dropdowns (matching
task-linked questions, results, and `taskAttention` by `taskKey` rather than
executor `botId`). Neither changes persistent ownership, ACLs, acceptance, or
notifications. The workspace brand header acts as the single
workspace switcher when `useHostFeatures().switchWorkspace` is enabled, and
both desktop sidebar and mobile drawer share the same stacked Quota + Settings
footer.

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

Chat shows a static title, an optional Remote desktop action and the Board icon.
Compact layouts show Remote desktop for an online Runner or an open connection.
Use the gear beside a Project to open `/projects/$projectId/settings`.
This page edits the Project details, icon, default location, and instructions,
and manages its Channels in place without navigating away. Links from Workspace
navigation or a confirmed Project Session set the project filter in the resource
URL. Choosing All removes the filter. Global entries start without a Project.
Back follows the unified 3-tier contract (`src/lib/route-parent.ts`): close top
overlay, else restore explicit `state.returnTo` / `WorkContext.drawerReturn`
(via `router.history.canGoBack() ? router.history.back() : router.navigate({ href })`),
else fall back to `parentRoute(pathname, search)`. Root pages including
`/settings/*` siblings return `undefined` when opened directly with no source;
entering `/settings` or `/settings/providers` from outside `/settings` attaches
`settingsReturnState(pathname, href)`. Direct `/projects/$projectId/settings`
visits return to Project Main when loaded and to `/projects` otherwise for both
header Back and native system Back.
On Bot sub-pages the header shows a breadcrumb instead of the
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
- Read the keyboard height from `dex-native-geometry`.
  On macOS, use the optional title bar height above the sidebar and the
  traffic light width beside the title bar when the sidebar is hidden.
  Clear the measurements on the next handshake.

- Read host actions with `useHostFeatures()`. The first complete
  `dex-native-geometry` event replaces the user agent defaults until the
  next handshake. Design lint limits reads of the platform and shell to the
  bridge, Shell, and workspace settings.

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
