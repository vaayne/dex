# Native client

## Ownership

- **Native (`apps/native`, NSGo):** Owns the OS lifecycle, workspace selection,
  the local `inapp` runtime, remote token sign-in through `core.Secrets`, and
  Quick Ask. The native store reads `/api/events/stream` and drives the badge,
  widgets, Live Activities, and `ask_user` notifications. Native also owns
  share intake.
- **Standalone Web (`apps/web`):** Owns the full workspace in the browser.
  Its navigation and sign-in do not change.

Dex uses a native shell with one warm WebView for each open workspace. See
[Native app setup](../../apps/native/README.md) for storage, builds, and signing.

## Native-first boundaries

- **Native shell:** All platforms share one responsive `SidebarShell` driven by
  window size. Mobile (`width < 640` or `height < 500`) uses bottom tabs on
  iOS and Android. On touch tablets, Pad (`640 <= width < 1024` and
  `height >= 500`) and Desktop (`width >= 1024` and `height >= 500`) both dock
  the full sidebar clamped to 320-360pt, with no icon rail or covering drawer
  and at least 44pt touch targets. Pointer Pad keeps the 56pt rail. macOS
  also has a drawer at both sizes. Desktop docks the sidebar for every
  platform. Only macOS can collapse it.
  NSGo owns the macOS
  title bar, material, and menus. Native owns the sidebar/rail/drawer,
  Live Sessions, All sessions, Search, and the header (the `[Bot ▾]` menu,
  chat actions, Session artifacts, and the always-present live status pill).
- **Warm canvas:** Mount one `DexEmbedded/1` WebView on the first Web route.
  It stays mounted across layout tier
  changes and shows Chat, Board, Task Detail, Artifacts, Integrations, and
  configuration pages.
  Hiding it on the native Bots and Sessions pages preserves the loaded document, stream,
  and current Web drafts until the workspace closes. Drafts follow standalone
  Web rules. Switching workspaces, forgetting a workspace, or returning to
  sign-in removes the canvas. See the
  [embedded pane contract](web.md#embedded-pane-contract).

## Connection and sign-in

Native checks `/api/health` without a credential. Only macOS `127.0.0.1`
may return success without authentication. If the server returns 401, Dex
checks the access token from `core.Secrets` or the native sign-in form. Dex
uses a Bearer header and does not follow redirects. The account is
`token:<canonical origin>`. Dex requests `SecretWhenUnlockedThisDeviceOnly`
where the platform supports it. Tokens never go into plain app storage. If
Dex cannot save the token in the secure store, it leaves the form open.
A 401 from the native workspace API returns to that form.

Dex writes a host-only `dex_session` cookie before it loads an authenticated
WebView. The cookie has `HttpOnly`, `SameSite=Strict`, and `Path=/`. HTTPS
origins also use `Secure`. On Apple, Dex waits for the write to the isolated
`WKWebsiteDataStore`. On Android, Dex writes through `CookieManager` and flushes
the store before loading. JavaScript cannot read the token. An embedded 401
returns to native sign-in.

On switch or forget, run `ClearSiteData` and delete the old origin's token
with `Secrets.Delete`. Keep data for two ports on the same host separate.
Android cookies are host-scoped, so clearing before a switch is mandatory.

## Embedded WebView bridge

The pane uses these signals and transports:

- The host adds `DexWorkspace/1` to the user agent, followed by
  `DexPlatform/macOS`, `DexPlatform/iOS`, or `DexPlatform/Android`. The
  pane also sends `DexEmbedded/1`. The Web client uses this token to omit
  its workspace shell and Bot title bar. `BotLayout` still owns the Main timeline.
- Web opens `dex-workspace://settings`. The host opens the native workspace
  switcher. This does not select a workspace or clear sign-in data.
- In local mode, the bridge sends HTTP requests to the in-process Dex server
  and streams SSE and OAR setup events as the server sends them. Apple uses `dex-local://workspace`.
  Android uses `https://local.dex.internal`. The Web bridge does not open a
  TCP listener. Remote workspaces use the server origin and do not use the
  local bridge.
- Local and remote pages can use the separate `dexHost` OS service bridge.
  WebKit accepts messages only from the main frame at the workspace origin.
  Android puts a new token in the top document at that origin after each load.
  Android accepts messages only with the live WebView and its current token.
  The host returns named JSON events at the workspace origin. On Android each
  event also checks the receiving page token. Only local workspaces can
  use `dexLocal` or the native `eval` command.

Do not copy React state into the native host. The local bridge carries HTTP,
not UI state. Quick Ask and the native store use the same workspace client.

## Navigation and OS services

- **Workspace recovery:** A saved remote server gets a recovery screen if the
  connection or pane fails. **Retry** checks the same origin. **Switch Workspace**
  opens the connection form. Opening the form alone does not clear sign-in data.
- **macOS:** `SidebarShell` owns the title bar, window drag area, and sidebar.
  The connection screen uses its own native drag area. Dex saves the sidebar
  width and visibility. The Dex, File, and View menus open native Settings,
  Board, and Search, or toggle the sidebar. The close button hides the main
  window. Use the Dock icon, tray **Show Dex**, or `Control+Option+Cmd+D`
  to restore it. `Cmd+Q` stops the local runtime and exits.
- **iOS and Android:** Restore the last valid route for each workspace.
  A launch link or shared draft takes priority. On first launch, open Bots
  in the Mobile tier and the default Bot Main Chat at larger sizes.
  In Mobile, show tabs on Bots, Board, Integrations, and Settings → General.
  Hide them on child pages and while an overlay, dialog, or keyboard is open.
  Board shows the attention count, capped at `99+`. Tap Bots again to scroll
  to the top. Pull to refresh or hold a Bot row to open its menu. On iPhone
  (`OSIOS`, Mobile tier) the header shows one title (the session title on
  child sessions, reached through the title menu for Bot context), the
  desktop sidebar drawer is not mounted, and the Bots root header carries
  an Artifacts icon beside Create Bot; parent and Task links stay reachable
  through Back and the Board tab.
- **Back:** Close native dialogs and Activity first. Then send
  `dex-native-back` for a Web overlay. Otherwise open the parent page.
  In the tab layout, Main Chat returns to Bots and task detail returns to
  Board. Bot pages return to their Bot. Global Automations and Artifacts
  return to Bots. All sessions returns to its source across filter changes.
  On iPhone, swipe from the leading edge for the same action.
- **Search:** `Cmd+K` or the native Search button opens `CommandDialog`. It
  includes Bots, open questions, owner reviews, workspace pages, macOS
  Quick Ask, and **Check for App Updates…** when the build supports in-app
  checks (`ManagedSelf` or `ManagedPage`). It routes directly inside the
  native window.
- **Appearance:** Settings → General stores and updates the choice of System,
  Light, or Dark through the `appearance` host message. Dex restores it at
  launch and sends `dex-native-appearance` to the ready pane. The widget
  follows the OS surface appearance. The native surfaces use the
  [Dex theme](../../apps/web/theme/tokens.json).
- **Reading width:** Desktop layout tier (`width >= 1024` and `height >= 500`)
  stores the chat reading width (`centered` or `wide`, up to `1280px`) under
  `dex.chat.width`, exposes a quick toggle in the Desktop chat header and the
  **Wide reading width** switch in **Settings → General** under Appearance, and
  synchronizes it bidirectionally with the ready embedded pane via
  `dex-native-chat-width` and `chatWidth`.
- **Pane readiness:** Web sends `{op: "ready", embedded: true}` after it attaches
  its listeners. Android sends a readiness event after it adds the page token.
  The host sends `dex-native-navigate` when it selects a different Web route.
  Web confirms the route with `embeddedRoute`, sends a child session title
  with `embeddedTitle`, reports the Runner desktop entry for the shell
  header with `embeddedDesktop` (the shell answers with
  `dex-native-desktop-toggle`), and reports open overlays with
  `embeddedOverlay`.
  The [quota bridge](web.md#cli-quota) supplies the sidebar, drawer and pointer Pad rail.
  Closing quota details returns keyboard focus to the entry or to the control
  that opened the drawer if the drawer has closed.
  On phones, the embedded General page shows quota above its settings.
  A report cannot replace a native page or an outbound route that Web has not
  confirmed. A return to the confirmed route only shows the canvas again.
  Web sends `openNativeRoute` for native pages and `authRequired` on a 401.
- **MCP OAuth and files:** The ready pane can request `mcpOAuth` with the start
  URL and nonce. The host opens the system session only for the workspace
  origin or local relay. It checks the callback and nonce before sending
  `dex-native-oauth-result`. A pane reset or unmount cancels pending OAuth.
  The pane uses the platform file picker.
- **Notifications:** The native store seeds open `ask_user` questions on its first
  load. It notifies only for new IDs. Web reports new live `notify_user` items
  when Chat is inactive or in the background. Initial and historical items
  do not send notifications. Notification actions focus the app
  and open the Session only if the workspace tag matches. Dex does not switch
  workspaces. The app icon badge follows the Board attention count.
- **Share intake:** Dex holds mobile text, links, images, and PDFs for the
  active workspace. It reads at most 10 files and 10 MiB per batch. Switching
  workspaces drops pending shares. Dex opens Main for the active Bot or the
  default Bot. The host sends `dex-native-share` with that Bot ID after Web
  reports readiness. Web adds the text and files to the matching Main draft.
- **Artifacts:** The workspace entry opens `/artifacts` in the canvas. The Chat
  header popover lists Artifacts from the current Session and links to the same
  workspace directory. Back from a Chat link returns to that Chat; a top-level
  Artifacts action clears that parent. `saveArtifact` downloads a fixed Version
  through the workspace API and opens the system save dialog. Legacy links
  download Version 1 by its old name. Local macOS also offers Quick Look and
  Reveal in Finder. The shared resolver accepts an Artifact ID and Version, not
  a host path, and opens only regular files below `<data dir>/artifacts`.
- **Apple HTML preview:** macOS and iOS 18.4 or later use an opaque sandboxed
  data frame for inline HTML. It runs scripts on open, but it cannot use the
  main-frame workspace bridge, read its cookies, open popups, or use the
  native file picker. In a Local workspace, WebKit blocks `dex-local:` requests
  from child frames before they reach the scheme handler. If the rule does not
  load, the workspace does not offer inline HTML. External resources can load
  within WebKit's rules. **Open standalone preview** uses a separate WKWebView
  with a nonpersistent data store and no workspace bridge. It denies workspace
  and file navigation and the file picker. iOS 17.0–18.3 has no public file picker
  veto and offers Source and Save.
- **Android HTML preview:** The workspace WebView cannot frame Artifact HTML.
  **Open preview** uses a separate WebView without a workspace bridge or file
  access. It denies third-party cookies, navigation, and requests other than
  its in-memory preview. Java compilation and APK validation do not prove
  isolation on a device.
- **Raw Artifact links:** Apple and Android workspace WebViews deny main-frame
  navigation to fixed Version and legacy Artifact byte URLs. The Local bridge
  refuses direct HTML and SVG documents from these routes but preserves raster
  images and byte reads. Local Artifacts shows Save guidance for SVG instead of
  requesting an inline image. Save uses the workspace client rather than navigation.
- **Network limit:** These platform controls do not promise offline HTML.
  In a browser the original response sandbox and CSP are unchanged; see
  [Artifacts](files.md#artifacts-and-file-delivery).
- **App info and updates bridge:** Once the embedded pane reports readiness,
  the host pushes `dex-native-app-info` with the app version, build, update
  management mode (`self`, `page`, `store`, `development`, `channel`, or
  `unavailable`), store name, available version, last check time, and in-app
  download/install phase and progress. Duplicate snapshots are skipped, and a
  pane reset clears the cache so reloads receive the initial snapshot. Web
  requests an interactive check with `checkAppUpdates`, which the host runs
  only when ready and `ManagedSelf` or `ManagedPage`.
- **Updates:** Stable Mac and Android releases update from their appcasts.
  Across macOS, iOS, and Android, **Settings → About** renders **This app**
  from `dex-native-app-info`, shows **Check for app updates** (and Search
  offers **Check for App Updates…**) for `self` and `page` builds, and shows
  a channel explanation for development or store-managed builds. Local
  workspaces hide server self-upgrade controls and explain that the workspace
  updates with the app. Development builds use `-channel none` and do not
  check. See
  [app update setup](../../apps/native/README.md#configure-app-updates).

The desktop local workspace uses the same tool environment as the server host.
Settings uses the login shell PATH for local OAR
probes, even before a Bot opens. On macOS, a desktop local workspace opens a
random port on `127.0.0.1` for OAR MCP. The listener accepts only
`/api/cli/mcp`, with a bearer token for the active CLI turn. The rest of the
workspace API stays in process. The native binary's `cli-mcp-bridge` command
runs without opening the UI. Dex closes the listener when the workspace closes.
The mobile local workspace opens no TCP listener at startup. It does not
provide an OAR MCP bridge or start a login shell. See
[the OAR MCP tool catalog](sessions.md#dex-tools-from-an-oar-cli) for supported
tools and exclusions.

On all three platforms, a local MCP OAuth start opens a separate relay on a
random port on `127.0.0.1`. It serves only `GET /mcp/oauth/start` and
`GET /mcp/oauth/callback`. It does not serve the workspace UI or API. The local
runtime closes the relay after 11 minutes of idle time or when the workspace
closes. A failed or cancelled attempt does not close the relay because another
attempt can use it. See [MCP browser authorization](skills-and-integrations.md#mcp-browser-authorization)
for the server contract.

## Native workspace views

- **Bots and Sessions:** Create a Bot from Bots, the sidebar, rail, or drawer. The
  global section lists Board, Automations (`/automations`, with `?bot=$botId`
  filter; `/b/$botId/automations` canonicalizes here), Artifacts, and
  Integrations. Bot rows show `[BotAvatar] [name] [status dot]` with a desktop
  context menu and no inline action buttons. On touch tablets, the docked
  sidebar adds a Sessions section below Bots for the active Bot (Main chat and
  live child Sessions from Board attention, capped at eight, plus All
  sessions); the pointer sidebar and drawer embed no Sessions section. The
  docked footer is a separate status area: CLI quota above the connected
  server/workspace row and Settings, set off by a rule from navigation. The
  header always shows the compact live status
  pill at the far right across Desktop, Pad, and Mobile. Below 640pt wide or 500pt high,
  Activity opens a bottom sheet. Otherwise, a 300pt panel overlays the right
  edge below 1280pt and docks at 1280pt or wider. Navigation closes a sheet
  or overlay and keeps a docked panel open. The app remembers the panel state
  across launches. The Mobile sheet leaves this preference unchanged.
  Command-period toggles Activity on macOS. The list uses the cross-Bot
  [Activity rules](sessions.md#activity-entry). Only a title report for the
  current, loaded non-Main Session records a native visit.
- **All sessions:** Open `/sessions` from Activity (**All sessions**) or the
  header `[Bot ▾]` menu. The Bot context menu or a
  legacy `/b/{botId}/sessions` link opens the list with that Bot selected.
  The list loads on demand, refreshes on the session topic, and searches by
  title or Bot name. Its row menu forks or compacts a Session or clears Main
  for its executing Bot. If the open Bot is deleted, the native view opens
  the default Bot.
- **Bot header:** Main Chat, child Sessions, and Bot sub-pages render a
  `[BotAvatar + Bot name + ChevronDown]` dropdown menu (`Main chat`,
  `Bot settings`, `Automations`, `All sessions`). Child Sessions show
  `/ Session` and origin/parent metadata after it; Bot sub-pages show their
  breadcrumbs after it. Chat headers render New isolated session (`SquarePen`),
  Session artifacts (`FolderOpen`, always visible, showing the count only when
  `> 0`, querying `includeDescendants=true`), and Desktop Wide reading width
  (`Maximize2`/`Minimize2`) separated by a vertical divider from the live
  status pill.
- **Board and Task Detail:** Board loads task lists on demand and keeps attention
  data in the native store. A question opens its Chat. An owner review opens Task
  Detail. An approval uses the review sequence shown on that screen. If the
  server returns a conflict, Dex reloads the Task and waits for a new decision.
  Request Changes requires a note.
- **Chat:** Dex streams the active Session and reloads its details when the
  session topic changes. It keeps earlier committed messages across reconnects.
  The history request has separate cursors for messages and notices. Expand a
  tool or reasoning block to load its full content if the server shortened it.
  Message and question retries use the same request ID if the request is unchanged.
  The Web canvas owns responsive composer settings and Jump placement. The host
  owns the keyboard and safe-area geometry. On iOS, a workspace file input opens
  an action sheet offering Photo Library (the system photo picker) or Choose
  Files (the document picker); picked photos reach WebKit as temporary files.

## Quick Ask, widgets, and Live Activities

- **Quick Ask on macOS:** Choose **Quick Ask…** from File or the Dex tray, or
  press `Control+Option+Cmd+Space`. The panel opens Main for the default Bot or
  the first available Bot. Click the Bot name to select the next Bot. Choose
  **Open in Dex** to open that Bot in the main window.
- **Quick Ask connections:** The panel uses the same client as the native
  store. It works with an in-process workspace, an open macOS loopback
  server, or a signed-in remote server. If sign-in is necessary, open the
  main window. Quick Ask does not read the WebView's sign-in data.
- **Quick Ask conversation:** The panel loads recent items from the Main
  Session stream. Escape, `Cmd+W`, or loss of focus hides the panel and closes
  the stream. **Reconnect** gets a new snapshot. A send retry uses the same
  message ID while the draft and Bot stay the same. **Stop** uses the run
  target from the live stream. A conflict cannot stop a later run.
- **Dex Status widget:** The native store loads Bots, Board attention, and
  held events when the change stream is ready. It refreshes the affected
  data on invalidation. It sends changes in counts, title, or route to the
  OS. The widget supports small, medium, rectangular, and circular sizes
  where the OS supports them. The host ignores duplicate badge, status,
  and `ask_user` messages from legacy pages.
- **Live Activity:** Dex adopts a running Dex activity at startup. It waits
  for the first status before it decides whether work is complete. A workspace
  switch or forget clears the widget and dismisses the running activity at once.
  On Android 13 or later, Live Updates require notification permission. Dex asks
  for permission on the first `ask_user` or `notify_user` alert. The user can also
  enable notifications for Dex in Android app notification settings.
- **Status links:** On iOS, a widget or Live Activity tap can open a Session.
  Android home-screen widgets also open Sessions. Dex opens the route only
  when the link's workspace tag matches the selected workspace. A tap does
  not change workspaces. On Android, the NSGo 0.4.0 Live Updates tap opens
  the app without direct Session routing.

## Shared kernel and ShellAdapter POC

The native Shell injects `HostCapabilities` into the WebView bridge. Shared code sends stable Action IDs with a `NavigationContract`; `ShellAdapter` performs host work and returns the next navigation state. The minimal contract lives in `apps/native/platform_contract.go` and is covered by `platform_contract_test.go`.

Web, iPhone, iPad, Android, and macOS share product state and serialized navigation fields. Web owns browser route rendering. Native owns OS chrome, safe-area and system Back behavior. Back closes `overlay` first, then permits route navigation. The fixture at `docs/fixtures/cross-platform-state.json` is the canonical POC input. This is an integration seam only. It does not migrate existing pages or alter shipped behavior.
