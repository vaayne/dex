# Native client

## Ownership

- **Native (`apps/native`, NSGo):** Owns the OS lifecycle, workspace selection,
  the local `inapp` runtime, remote token sign-in through `core.Secrets`, and
  Quick Ask. The native store reads `/api/events/stream` and drives the badge,
  widgets, Live Activities, and `ask_user` notifications. Native also owns
  share intake.
- **Standalone Web (`apps/web`):** Owns the full workspace in the browser.
  Its navigation and sign-in do not change.

Dex opens Bots, Sessions, Board, Task Detail, and Chat in the native shell.
It uses a WebView for secondary pages. See
[Native app setup](../../apps/native/README.md) for storage, builds, and signing.

## Native-first boundaries

- **Native shell:** Desktop uses `SidebarShell`. NSGo owns the macOS
  title bar, material, and menus. Mobile uses `TabShell` and a `base.Nav` stack
  of `NavPage` views. Native opens `CommandDialog` on `Cmd+K`.
- **Native workspace:** Native owns Bots, Sessions, Board, Task
  Detail, and Chat. Use `ui/chat` and `ui.TextView` for the conversation.
  Set `OpenLinks: false` on Markdown views. In `OnLinkPress`, send known Dex
  paths to native navigation. For an external HTTP or HTTPS link, ask for
  native confirmation before opening the browser. Ignore other schemes.
- **Embedded WebView:** Mount `DexEmbedded/1` only for a visible
  Layer 3 route. Reuse it between Layer 3 routes and unmount it on exit.
  It serves `/integrations`, `/settings/{general,providers,runners,secrets,plugins,archived,about}`,
  `/b/{botId}/{bot,integrations,channels,automations,secrets}`, and
  `/board/results/{runId}`. The pane sends `openNativeRoute` through `dexHost`
  for native destinations. Keep MCP OAuth and the file picker. See the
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
  its workspace shell and hidden Main timeline.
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
- **iOS and Android:** `TabShell` owns the Bots, Board, Integrations, and Settings
  tabs. Each tab has a navigation stack. A pushed page, the search dialog, or
  the keyboard hides the tab bar. Board shows up to `99+` attention items.
- **Search:** `Cmd+K` or the native Search button opens `CommandDialog`. It
  includes Bots, open questions, owner reviews, workspace pages, and macOS
  Quick Ask. It routes directly inside the native window.
- **Appearance:** The native Settings index stores the choice of System, Light,
  or Dark. Dex restores it at launch and sends `dex-native-appearance` to the
  ready pane. The widget follows the OS surface appearance. The native surfaces
  use the [Teapot theme](../../apps/web/theme/dex-teapot.json).
- **Pane readiness:** Web sends `{op: "ready", embedded: true}` after it attaches
  its listeners. Android also triggers readiness after it installs the page
  token. When an old remote server does not confirm readiness, the native pane
  shows an upgrade notice. The host sends `dex-native-navigate` to reuse a pane
  for consecutive configuration pages. An explicit native selection sends the
  route again even if it matches the last selection. Web sends `openNativeRoute`
  for native pages and `authRequired` on a 401.
- **MCP OAuth and files:** The ready pane can request `mcpOAuth` with the start
  URL and nonce. The host opens the system session only for the workspace
  origin or local relay. It checks the callback and nonce before sending
  `dex-native-oauth-result`. A pane reset or unmount cancels pending OAuth.
  The pane uses the platform file picker.
- **Notifications:** The native store seeds open `ask_user` questions on its first
  load. It notifies only for new IDs. When Chat is inactive or in the
  background, a new live `notify_user` item can also send a system notification.
  Initial and historical items do not send notifications. Notification actions focus the app
  and open the Session only if the workspace tag matches. Dex does not switch
  workspaces. The app icon badge follows the Board attention count.
- **Share intake:** Dex holds mobile text, links, images, and PDFs for the
  active workspace. It reads at most 10 files and 10 MiB per batch. Switching
  workspaces drops pending shares. Dex opens Main for the active Bot or the
  default Bot. It adds the text and uploads files to that Bot's Chat draft.
  If an upload fails, the file stays in the draft until the user retries or
  discards it.
- **Artifacts:** The native **Save** action downloads the file through the
  workspace API and opens the system save dialog. It does not send credentials
  to the browser. Only a local macOS workspace can open **Quick Look** or
  **Reveal in Finder**. The host checks that the file is a regular file in the
  Bot artifact directory.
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

- **Bots and Sessions:** Create a Bot from the Bots list. Open its Session list
  from the Chat header or desktop sidebar. The list loads on demand and refreshes
  when the session topic changes. Archive and restore a Session from its actions.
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
