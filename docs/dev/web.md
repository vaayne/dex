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

## Session controls

The unified Session Header and Session Switcher own session navigation. On Chat
routes the desktop header shows `Bot / Session title` as a Popover trigger
(`⌘J` / `Ctrl+J`); phones show the same identity as a centered two-line trigger
that opens a Bottom Sheet. Both render `SessionSwitcherPanel`: the only
`+ New session` action, title/Task-key search, Bot avatar pills, a pinned Main
chat row, the complete parent/child Session tree ordered by latest activity,
live statuses that update in place, per-row and bulk mark-read actions, and an
`All sessions` link to `/sessions?bot=<botId>`. The sidebar and drawer contain
no Sessions list.

The header's unified `More` menu is identical on Web and native: `Artifacts`,
`Remote desktop: <Runner>` when available, `Automations`, and `Bot settings`.
Artifacts opens `/artifacts?bot=<current Bot>`; there is no Session artifacts
popover. On Bot sub-pages the header shows a breadcrumb instead of the
switcher trigger and omits chat-only actions.

Select a model and its thinking level in one operation. Default clears the
level override. Use default clears both Session overrides.

The location editor keeps a separate draft path for each Runner until it
closes. Only Follow bot inherits a custom Bot path. A new explicit selection
starts in the Bot workspace. Recent and Browse can open a sandbox, so the
editor loads them only on request. Apply saves a Session or Bot location.
For an Automation it updates the form until the Owner saves the Automation.
If a Session write fails, read the location back. Block input until Dex can
confirm the selection or the Owner confirms the saved location.

## Embedded pane contract

A native workspace needs Dex v0.21.0 or later. If the user agent has
`DexWorkspace/1` without `DexEmbedded/1`, show the update notice before the
workspace loads. Link to GitHub Releases on macOS and Android. Show only the
notice on iOS until Dex publishes an App Store link.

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
