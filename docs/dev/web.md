# Web client

## Web shell and surface hosting

`cmd/dex` embeds the compiled NSGo WebAssembly shell (`apps/web/shell`) by
default and mounts the keep-alive React Web Surface (`apps/web`,
`web.TranscriptHandler()`) at `/transcript/`.

- Run `mise run build web-nsgo` (or `mise run build server`) to compile
  `apps/web`, build `apps/native` for `web`, and stage Brotli-only assets into
  `apps/web/shell/dist/`.
- `.mise/scripts/stage-web-shell` drops uncompressed `.wasm` and `.wasm.gz`
  copies, precompresses JS/CSS/JSON to `.br`, injects `<base href="/">` first
  in `<head>`, and injects `<link rel="modulepreload">`, `<link rel="preload">`,
  `<link rel="stylesheet">`, and `<meta name="dex-transcript-*">` hints from
  `apps/web/dist-transcript/manifest.json`.
- `apps/web/shell` serves `.br` assets directly with `Content-Encoding: br`,
  `Vary: Accept-Encoding`, and immutable caching for hashed filenames, and
  stream-decompresses to `gzip` or identity for plain-HTTP clients without
  Brotli support. Missing static assets return `404` rather than `index.html`.
- When `apps/web/shell/dist/` contains only `.gitkeep` (an unbuilt checkout),
  `webshell.Handler` falls back to `web.Handler()`. Build with
  `mise run build server-legacy` (`-tags legacy_web`) to force the legacy React
  SPA.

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

Below 40 rem, the workspace shows four tabs on Bots, Board, Integrations,
and Settings. The tab bar has its own row below the page scroll area. Board
shows the attention count, with a limit of 99+ in the badge. Settings shows
a dot for provider errors. Open overlays and the soft keyboard hide the tabs.
Use the header Back link from a subpage. Search on Bots finds Bot names and
Session titles across the workspace. The Bot list starts directly
below the filter. On phones, open Settings and select Providers to see
CLI usage. The Providers row shows a dot for provider errors only.

At 40 rem and above, the sidebar or its rail provides workspace navigation.
The rail opens a drawer when the sidebar is unavailable. The Settings entry
opens General at these widths.

The Providers and Runners pages use `SettingsDrawer` for setup and edits.
If Dex saves a Provider but cannot list its models, keep the form open.
Retry with the saved key.

Add Runner contains Quick Connect. It opens the form for the selected connection.
Issues shows only Local and Machines that need attention. All restores SSH and
Sandbox connections. The Sandbox test shortcut opens the drawer with a cost
warning. Only Test connection can start the temporary Sandbox for a test.
After Dex creates an Outbound Machine, use its ID to read the connection
state from the Runner list. The user can close the drawer while Dex waits.

## Session controls

Wide desktop Chat uses a 272 px right Sessions sidebar beside the inset
`.dex-main-pane` card, matching the outer left sidebar. It requires
`(min-width: 1024px) and (pointer: fine)` and a main stage beside the left
sidebar at least 840 px wide, measured with `ResizeObserver`. Narrow desktop
and tablet Chat open the same Sessions list in a right slide-over drawer. The
header shows only `Sessions` and a quiet `+` button (no duplicate search box),
and leads Main chat and every session row with a 20 px `BotAvatar` slot. The
rail stays mounted across Session switches in `BotPane` and reuses its
Session, Task, and Board attention queries. One click opens a Session and keeps
the rail open with its scroll position. The trailing `PanelRight` button or
`⌘⌥B` toggles the docked rail (storing `dex-chat-session-rail`) or the narrow
drawer. The left sidebar uses two states (`open` / `collapsed`, toggled with
`⌘B`), places `Search ⌘K` directly above Board, and opens as a left drawer on
narrow desktop windows. The header title is static on desktop and tablet
(phones keep the two-line switcher trigger), with trailing controls ordered
`[⋮] [PanelRight]`. An open Remote desktop panel or a stage narrower than the
threshold yields the docked rail without changing the stored preference, and
closing the other panel or widening restores it.

Use `⌘1`–`⌘9` to switch Bots and `⌘⌥1`–`⌘⌥9` to switch Sessions (`1` is Main
chat). Holding `⌘` (or `Ctrl` off Apple platforms) displays matching shortcut
hint badges. On macOS, the native shell forwards unhandled `Escape` presses to
the ready WebView so dialogs and stop-run respond consistently.

The Shell owns one search dialog for Web and native commands. The sidebar
and `⌘K` open All bots. The Chat title trigger on narrow or touch layouts and
`⌘J` select the Bot from the route. Outside a Bot route, `⌘J` opens All bots. The scope selector changes
the results in place. Use Left and Right in an empty search field to cycle
through All and the Bots. With text in the field, hold Control to switch Bots
and keep the query. Tab moves between controls. On a Bot route, press `Ctrl+J` in the search field to
switch between that Bot and All bots. The dialog focuses the field on open.
Both scopes use the same search ranking and show the Bot name on each Session.
The scope filters Bots, Sessions, and the All sessions link. Workspace pages
remain available. On a Bot route, New and Main use the selected Bot or the route
Bot when the scope is All bots.
Use the arrow keys or `Ctrl+N` and `Ctrl+P` to move through visible results.
Enter opens the selection. Escape returns focus to the opener.

Use `⌘/` outside an editor to see keyboard shortcuts. Use Ctrl in place of
Command on Windows and Linux. Browsers can reserve key combinations.
The Board, Sessions, Artifacts, Automations, and Integrations pages handle
their own list navigation. Chat gives focus to the Composer after a Session
change. Escape stops generation only when no overlay has focus or is open.

The header's unified `More` menu is identical on Web and native: `Artifacts`,
`Remote desktop: <Runner>` when available, `Automations`, and `Bot settings`.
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
closes. Only Follow bot inherits a custom Bot path. A new explicit selection
starts in the Bot workspace. Recent and Browse can open a sandbox, so the
editor loads them only on request. Apply saves a Session or Bot location.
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
- Use `dex-native-command` for Search, the Session Switcher, the sidebar
  toggle, Settings, Board, and New Session. Back closes the top Web overlay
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
