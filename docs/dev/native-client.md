# Native client

## Ownership

- **Native (`apps/native`, NSGo):** Owns the OS lifecycle, workspace selection,
  the local `inapp` runtime, remote token sign-in through `core.Secrets`, and
  Quick Ask. The native store reads `/api/events/stream` and drives the badge,
  widgets, Live Activities, and `ask_user` notifications. Native also owns
  share intake.
- **Standalone Web (`apps/web`):** Owns the full workspace in the browser.
  Its navigation and sign-in do not change.

`DexShell/2` is the only supported native workspace protocol. Web shows an
update notice for legacy `DexWorkspace/1` user agents without `DexShell/2`.
Older `DexEmbedded/1` apps that time out waiting for `navigationModel` show
"Navigation unavailable". Update those apps to a release that uses `DexShell/2`.

Dex uses a native shell with one warm WebView for each open workspace. See
[Native app setup](../../apps/native/README.md) for storage, builds, and signing.

## Native-first boundaries

- **Thin shell:** Mount one full-screen `DexShell/2` WebView at the workspace
  root. Keep it mounted across routes, window sizes, and rotation.
  Switching workspaces, forgetting a workspace, or returning to sign-in
  removes the WebView.
- **Workspace UI:** Web owns routes, the Board list,
  and all details. macOS uses the same React sidebar and Board rail as desktop Web.
  The Mac host sends `DexShell/2` without `DexNativeNav/1`. It keeps the native
  attention feed for badges and notifications. It reads a Bot name only when a
  new question needs it. Tablets and older hosts can negotiate native navigation. See the [thin shell contract](web.md#thin-native-shell-contract).
- **Phone navigation:** Only iOS and Android phone hosts advertise `DexPhoneChats/1` with `DexNativeNav/1`. Web confirms `phoneChats` at ready. Below 640 points, NSGo owns Bots (`/bots`) and requests main previews while the list is mounted. Previews skip withdrawn inputs. A reply newer than the session read time is unread. The visible phone Main chat marks replies as seen without changing Board status. Web reports the current tab roots in `routeState`. Show Bots, Projects, and Board in that order. Use the top left gear for global Settings, which links to Integrations, Artifacts, Automations, and the workspace switcher. The top right plus creates a Bot, Project, or Task. Projects uses the Web list and opens `/b/coordinator/s/$sessionId` with `Project.mainSessionId`. The Projects list stays mounted across rotation. Only an entry opened or created from that list carries its Coordinator session ID in history state. Back restores the list even in landscape. The Board tab sends the `board` command to restore the last Board route in this workspace. Explicit links and keyboard shortcuts keep their own destinations. Board remembers the Completed disclosure and scroll offset for each project, Bot and search filter. Without a manual choice, Completed expands when there is no active work. Artifacts keeps its entry route because a Bot filter can change. Both Back controls close the version picker and detail before they leave the list. Mac and tablet windows keep their existing navigation at all widths. A detail, overlay or keyboard hides the tabs. The list stays mounted under the workspace scope. Without this handshake, Web keeps its home screen.
- **Bots data:** Mobile hosts request `mainPreviews=true` on Board attention refresh. One query compares the latest Main user input and settled user reply per Bot. Each preview contains at most 160 characters and its timestamp. Older servers can omit the field. The Bots list shows Unread only when the Main preview has `unread: true`.
- **OS services:** Native owns the connection screen, secure credentials,
  the workspace switcher, file pickers, the separate HTML preview, notices,
  the status widget, Live Activities, and macOS Quick Ask.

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
the store before loading. JavaScript cannot read the token. A workspace 401
returns to native sign-in.

On switch or forget, run `ClearSiteData` and delete the old origin's token
with `Secrets.Delete`. Keep data for two ports on the same host separate.
Android cookies are host-scoped, so clearing before a switch is mandatory.

## Workspace WebView bridge

The pane uses these signals and transports:

- The host adds `DexWorkspace/1` to the user agent, followed by
  `DexPlatform/macOS`, `DexPlatform/iOS`, or `DexPlatform/Android`. The
  WebView also sends `DexShell/2`.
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
- Each native shell sends `dex-native-geometry` when the pane is ready and
  when its environment changes. The [bridge fixture](../fixtures/host-bridge.json)
  keeps the five flat measurements for older pages. The same event reports
  the shell, navigation, touch input, text scale and available host features.
  The host still checks permissions when it handles an action.

Do not copy React state into the native host. The local bridge carries HTTP,
not UI state. Quick Ask and the native store use the same workspace client.

## Navigation and OS services

- **Workspace recovery:** A saved remote server gets a recovery screen if the
  connection or pane fails. **Retry** checks the same origin. **Switch Workspace**
  opens the connection form. Opening the form alone does not clear sign-in data.
- **macOS:** NSGo hides the system title bar and keeps the traffic lights.
  It adds an 8 pt drag strip and a leading drag area up to 52 pt wide.
  Both areas disappear in full screen. Dex reports the title bar height
  and traffic light width in `dex-native-geometry`. The app menus send
  `dex-native-command` for Settings, New Session, Board, Search, Sessions,
  and Toggle Sidebar. The close button hides the window. Use the Dock,
  tray **Show Dex**, or `Control+Option+Cmd+D` to restore it.
- **Startup on iOS and Android:** With `DexPhoneChats/1` below 640 points, open Bots. Otherwise Web restores the last route for the
  workspace. On first launch, Web opens Bots below 40 rem and Main at
  larger widths. A queued system link or share can select another route.
- **Back:** The native workspace switcher and HTML preview take Back first.
  Web reports `canGoBack` when an overlay is open or the route has a parent.
  Native sends `dex-native-back` only when Web can handle it. Web closes the
  top overlay first or opens the parent route. Android can leave Dex at a
  root page. On iOS, swipe from the leading edge for the same action.
- **Appearance:** Web sends the saved System, Light, or Dark choice with
  `appearance`. Native applies it and sends `dex-native-appearance` to Web.
  The native container and WebView use the Atelier background color before
  the page loads. Local macOS keeps the background clear so the sidebar
  window material shows through. Remote macOS and iOS use an opaque color.
  Android shows the themed root behind the WebView.
- **Geometry:** Web applies safe-area insets on all mobile window sizes.
  Native reserves the keyboard inset only while the keyboard is visible.
- **Readiness:** Web installs its listeners and sends
  `{op: "ready", embedded: false}`. Android repeats the handshake after
  it sets the page token. The host then sends waiting routes with
  `dex-native-navigate` and sends pending shares. Web sends `authRequired`
  when the server returns 401.
- **MCP OAuth and files:** The ready pane can request `mcpOAuth` with the start
  URL and nonce. The host opens the system session only for the workspace
  origin or local relay. It checks the callback and nonce before sending
  `dex-native-oauth-result`. A pane reset or unmount cancels pending OAuth.
  The pane uses the platform file picker.
- **Notifications and Live Activities:** The native store seeds open `ask_user` questions on its first
  load. It notifies only for new IDs. Web reports new live `notify_user` items
  when Chat is inactive or in the background. Initial and historical items
  do not send notifications. Notification actions focus the app
  and open the Session only if the workspace tag matches. Dex does not switch
  workspaces. The app icon badge follows the Board attention count. The
  `dex_status` Home Screen widget keeps the workspace summary. Live Activities
  track only Bot Main sessions (one per active Bot) with live phase, tool
  progress, elapsed timer, stalled state, and Lock Screen / Dynamic Island
  actions to stop a running turn or answer an open question (up to three
  options).
- **Share intake:** Dex holds mobile text, links, images, and PDFs for the
  active workspace. It reads at most 10 files and 10 MiB per batch. Switching
  workspaces drops pending shares. The host sends `dex-native-share` after
  Web reports readiness. Web chooses the target Bot, adds the text and files
  to its draft, and opens Main.
- **Artifacts:** The workspace entry opens `/artifacts` in the canvas. The Chat
  More menu's Artifacts item opens the same global directory filtered to the
  current Bot; there is no header popover. Back from a Chat entry returns to
  that Chat; a top-level Artifacts action clears that parent. `saveArtifact` downloads a fixed Version
  through the workspace API and opens the system save dialog. Legacy links
  download Version 1 by its old name. Local macOS also offers Quick Look and
  Reveal in Finder. Other workspaces show a disabled Reveal action with the reason.
  The shared resolver accepts an Artifact ID and Version, not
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
- **App info and updates bridge:** Once the workspace reports readiness,
  the host pushes `dex-native-app-info` with the app version, build, update
  management mode (`self`, `page`, `store`, `development`, `channel`, or
  `unavailable`), store name, available version, last check time, and in-app
  download/install phase and progress. Duplicate snapshots are skipped, and a
  pane reset clears the cache so reloads receive the initial snapshot. Web
  requests an interactive check with `checkAppUpdates`, which the host runs
  only when ready and `ManagedSelf` or `ManagedPage`.
- **Updates:** Stable Mac and Android releases update from their appcasts.
  Across macOS, iOS, and Android, **Settings → About** renders **This app**
  from `dex-native-app-info`, shows **Check for app updates** for `self` and
  `page` builds, and shows a channel explanation for development or
  store-managed builds. Local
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

## Workspace pages

Web uses its [workspace navigation](web.md#workspace-navigation) and
[Session controls](web.md#session-controls) on each platform. On iOS, a
workspace file input offers Photo Library or Choose Files. Dex gives WebKit
temporary files for the photos.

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
  where the OS supports them.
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
