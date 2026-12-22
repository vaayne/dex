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
- Main can stay mounted while hidden. Browser tests must skip inert subtrees.
  Hidden Main and Board cards must not load [Artifact previews](files.md#artifacts-and-file-delivery).

## Workspace navigation

Below 40 rem, the workspace shows four tabs on Bots, Board, Integrations,
and Settings. The tab bar has its own row below the page scroll area. Board
shows the attention count, with a limit of 99+ in the badge. Settings shows
a dot for provider errors. Open overlays and the soft keyboard hide the tabs.
Use the header Back link from a subpage. Search on Bots finds Bot names and
Session titles across the workspace. Open CLI quota from the Bots page.

At 40 rem and above, the sidebar or its rail provides workspace navigation.
The rail opens a drawer when the sidebar is unavailable. The Settings entry
opens General at these widths.

## Session controls

The unified Session Header and Session Switcher own session navigation. On Chat
routes the desktop header shows `Bot / Session title` as a Popover trigger
(`⌘J` / `Ctrl+J`); phones show the same identity as a centered two-line trigger
that opens a Bottom Sheet. Both surfaces use a two-row header with search,
`+ New`, All, Chats, Tasks, and a Bot dropdown. The Main link appears when the
Owner can go back to Main or open another Bot. Group trees as Active, Today,
or Earlier. Open active trees and trees that contain the current Session by
default. Search ignores the category filter and shows flat title and Task-key
matches. The scroll area has per-row and bulk mark-read actions. The fixed
footer links to `/sessions?bot=<botId>` and shows the total for that Bot.

The header's unified `More` menu is identical on Web and native: `Artifacts`,
`Remote desktop: <Runner>` when available, `Automations`, and `Bot settings`.
Artifacts opens `/artifacts?bot=<current Bot>`. The Workspace sidebar opens
the shared `/artifacts` directory. On Bot sub-pages the header shows a breadcrumb instead of the
switcher trigger and omits chat-only actions.

The desktop Model Picker uses a Provider rail and a searchable model list.
On phones, Provider groups open in a vertical accordion. The Thinking bar
stays below the list. On desktop, hover a model or use the arrow keys to
preview its thinking levels. On phones, select a reasoning model first. The
sheet stays open so the Owner can select a thinking level. Selecting a level
saves the model and closes the picker. Default clears the level override.
Use default clears both Session overrides.

The location editor keeps a separate draft path for each Runner until it
closes. Only Follow bot inherits a custom Bot path. A new explicit selection
starts in the Bot workspace. Recent and Browse can open a sandbox, so the
editor loads them only on request. Apply saves a Session or Bot location.
For an Automation it updates the form until the Owner saves the Automation.
If a Session write fails, read the location back. Block input until Dex can
confirm the selection or the Owner confirms the saved location.

## Embedded pane contract

A user agent with `DexWorkspace/1` must include `DexEmbedded/1` or
`DexShell/2`. For older clients, show the update notice before the workspace
loads. Link to GitHub Releases on macOS and Android. Show only the notice
on iOS until Dex publishes an App Store link.

With `DexEmbedded/1`, the native shell owns navigation around the Web pane.
Keep the Web pane mounted across native pages so drafts survive. Preserve
query parameters when the host and Web exchange routes.

- Send readiness after installing the event listeners. Repeat the handshake
  when Android supplies a page token. Once the Bot list is available, send
  the full [navigation model](../../apps/web/src/lib/navigation-model.ts)
  and Board badge. Send them again on changes and after a new handshake.
- Resolve `dex-native-action` in the embedded shell. Use the router in an
  active Web pane. For Chat from a native list, send `openNativeRoute`
  and wait for the host to show the pane. For `refreshNavigation`, refetch
  the Bot list and Board attention without navigating.
- Report the current route, child Session title, and open overlays to the
  host. Back closes the top Web overlay before it changes the route.
- Use the [native bridge](../../apps/web/src/lib/native-host.ts) for host
  services. Follow the [native client contract](native-client.md#navigation-and-os-services)
  for route ownership, shortcuts, and platform capabilities.
- Read host actions with `useHostFeatures()`. The first complete
  `dex-native-geometry` event replaces the user agent defaults until the
  next handshake. Only the bridge, Shell and workspace settings can read
  the platform, shell and navigation mode. Design lint checks these imports.

## Thin native shell contract

With `DexShell/2`, Web owns the workspace navigation. If both shell tokens
are present, `DexEmbedded/1` takes precedence. The thin shell uses the shared
native bridge for appearance, authentication, shares, Back, haptics, and
other host services.

- Send `ready` with `embedded: false` after installing the listeners and on
  `dex-host-ready`. Publish the Board badge after each handshake and when
  the count changes.
- Use `dex-native-command` for Search, the Session Switcher, the sidebar
  toggle, Settings, Board, and New Session. Back closes the top Web overlay
  first. If no overlay is open, Back on a subpage opens its parent route.
- Use the keyboard height from `dex-native-geometry` to hide the phone tabs.
  On macOS, use the optional title bar height above the sidebar and the
  traffic light width beside the title bar when the sidebar is hidden.
  Clear the measurements on the next handshake.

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
mark. The desktop panel opens beside the quota button. Below 40 rem, the same
content opens in a bottom sheet. Only the provider list scrolls.

The native host sends `dex-native-quota-visible` with a boolean or `phone`
for the four-tab Settings entry. The pane reports `embeddedQuota` for its route
and opens details on `dex-native-quota-open`. The host ignores reports from
inactive routes. A hidden canvas or an inactive host window suspends automatic
reads. Manual refreshes finish even if the user closes the panel. The native shell
uses the Settings count until a visible pane supplies a summary.
