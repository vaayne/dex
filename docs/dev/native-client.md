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
  window size: Mobile (`width < 640` or `height < 500`) uses a left overlay
  drawer, Pad (`640 <= width < 1024` and `height >= 500`) adds a docked 56pt
  icon rail beside the drawer, and Desktop (`width >= 1024` and
  `height >= 500`) docks the collapsible wide sidebar. NSGo owns the macOS
  title bar, material, and menus. Native owns the sidebar/rail/drawer,
  Sessions, Search, and the Chat header popovers (Sessions and Session
  artifacts).
- **Warm canvas:** Mount one `DexEmbedded/1` WebView on the first Web route
  (starting at the default Bot Main Chat). It stays mounted across layout tier
  changes and shows Chat, Board, Task Detail, Artifacts, Integrations, and
  configuration pages.
  Hiding it on the native Sessions page preserves the loaded document, stream,
  and current Web drafts until the workspace closes. Drafts follow standalone
  Web rules. Switching workspaces, forgetting a workspace, or returning to
  sign-in removes the canvas. See the
  [embedded pane contract](../../apps/web/AGENTS.md#embedded-pane-contract).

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
  and returns HTTP responses, including SSE. Apple uses `dex-local://workspace`.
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
- **iOS and Android:** Use the same responsive sidebar shell (drawer on Mobile,
  56pt icon rail plus drawer on Pad, docked wide sidebar on Desktop). Opening
  the drawer dismisses the software keyboard. Back closes a native dialog or
  drawer first, then sends `dex-native-back` for a Web overlay, then opens the
  parent route for child pages. Main Chat, Board, Integrations, and Global
  Settings are top-level routes. Back from Sessions returns to the Chat that
  opened it. Board shows up to `99+` attention items.
- **Search:** `Cmd+K` or the native Search button opens `CommandDialog`. It
  includes Bots, open questions, owner reviews, workspace pages, and macOS
  Quick Ask. It routes directly inside the native window.
- **Appearance:** Settings → General stores and updates the choice of System,
  Light, or Dark through the `appearance` host message. Dex restores it at
  launch and sends `dex-native-appearance` to the ready pane. The widget
  follows the OS surface appearance. The native surfaces use the
  [Teapot theme](../../apps/web/theme/dex-teapot.json).
- **Reading width:** Desktop layout tier (`width >= 1024` and `height >= 500`)
  stores the chat reading width (`centered` or `wide`, up to `1280px`) under
  `dex.chat.width`, exposes a toggle button in the Chat header, and
  synchronizes it bidirectionally with the ready embedded pane via
  `dex-native-chat-width` and `chatWidth`. Mobile and Pad tiers omit the
  toggle.
- **Pane readiness:** Web sends `{op: "ready", embedded: true}` after it attaches
  its listeners. Android sends a readiness event after it adds the page token.
  The host sends `dex-native-navigate` when it selects a different Web route.
  Web confirms the route with `embeddedRoute`, sends a child session title
  with `embeddedTitle`, and reports open overlays with `embeddedOverlay`.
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
- **Artifacts:** The Chat header **Artifacts** popover lists Artifacts published
  in the active Session and includes an **All artifacts** action that opens
  `/b/<botId>/artifacts` in the warm canvas. Clicking an item opens that Artifact
  directly in the full preview page. Web `saveArtifact` requests download a fixed
  Version through the authenticated workspace API and open the system save dialog.
  Legacy links download Version 1 by its old name. Only a local macOS workspace
  can use **Quick Look** or **Reveal in Finder**, for the latest Version or for a
  listed Version. The shared resolver opens `<data dir>/artifacts` as one
  `os.Root` and accepts only a regular file. The bridge accepts the Artifact ID
  and Version. It does not accept a host path. In embedded macOS and supported
  iOS chat, a published HTML card can open one preview. The trusted canvas
  sends the fixed Artifact ID, Version, slot, and viewport rectangles. Native
  reads at most 512 KiB from the workspace and places the preview in a separate
  WebKit view with a non-persistent store and no workspace bridge or credentials.
  That view clips to the visible part of the slot without resizing its page.
  Its sandbox allows scripts and normal network requests. A local preview does
  not receive the private workspace scheme handler. iOS requires 18.4 or later
  to deny WebKit's file picker. Older iOS versions and Android keep the existing
  Open and Download controls. The Artifacts viewer does not use this preview.
- **Updates:** Stable Mac and Android releases update from their appcasts.
  Development builds use `-channel none` and do not check. See
  [app update setup](../../apps/native/README.md#configure-app-updates).

The desktop local workspace uses the same tool environment as the server host.
Settings checks the login shell PATH for local CLI detection and local ACP
probes, even before a Bot opens. On macOS, a desktop local workspace opens a
random port on `127.0.0.1` for ACP MCP. The listener accepts only
`/api/acp/mcp`, with a bearer token for the active CLI turn. The rest of the
workspace API stays in process. The native binary's `acp-mcp-bridge` command
runs without opening the UI. Dex closes the listener when the workspace closes.
The mobile local workspace opens no TCP listener at startup. It does not
provide an ACP MCP bridge or start a login shell. See
[the ACP MCP tool catalog](sessions.md#dex-tools-from-an-acp-cli) for supported
tools and exclusions.

On all three platforms, a local MCP OAuth start opens a separate relay on a
random port on `127.0.0.1`. It serves only `GET /mcp/oauth/start` and
`GET /mcp/oauth/callback`. It does not serve the workspace UI or API. The local
runtime closes the relay after 11 minutes of idle time or when the workspace
closes. A failed or cancelled attempt does not close the relay because another
attempt can use it. See [MCP browser authorization](skills-and-integrations.md#mcp-browser-authorization)
for the server contract.

## Native workspace views

- **Bots and Sessions:** Create a Bot from the sidebar, rail, or drawer. Open
  its Session list from the Chat header or sidebar context menu. The list loads
  on demand and refreshes when the session topic changes. Archive and restore a
  Session from its actions. Both the docked Desktop sidebar and the Mobile/Pad
  left drawer list active, recent, and current Sessions under each Bot with their
  [sidebar state](sessions.md#sidebar-state). The Chat header shows the highest-priority
  live Session state as an icon. Its accessible name includes the count.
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
  owns the keyboard and safe-area geometry.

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
