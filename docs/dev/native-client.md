# Native client

## Ownership

- **Native (`apps/native`, NSGo):** Owns the OS lifecycle, workspace selection,
  the local `inapp` runtime, remote token sign-in through `core.Secrets`, and
  Quick Ask. The native store reads `/api/events/stream` and drives the badge,
  widgets, Live Activities, and `ask_user` notifications. Native also owns
  share intake.
- **Standalone Web (`apps/web`):** Owns the full workspace in the browser.
  Its navigation and sign-in do not change.

The native client still uses the full WebView shell in Stage 1. The next
stages move navigation and primary views into NSGo. See
[Native app setup](../../apps/native/README.md) for storage, builds, and signing.

## Native-first boundaries

- **Native shell (Stage 2):** Desktop uses `SidebarShell`. NSGo owns the macOS
  title bar, material, and menus. Mobile uses `TabShell` and a `base.Nav` stack
  of `NavPage` views. Native opens `CommandDialog` on `Cmd+K`.
- **Native workspace (Stage 3):** Native owns Bots, Sessions, Board, Task
  Detail, and Chat. Use `ui/chat` and `ui.TextView` for the conversation.
  Set `OpenLinks: false` on Markdown views. In `OnLinkPress`, send known Dex
  paths to native navigation. For an external HTTP or HTTPS link, ask for
  native confirmation before opening the browser. Ignore other schemes.
- **Embedded WebView (Stage 2):** Mount `DexEmbedded/1` only for a visible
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

Stage 2 will set a host-only `dex_session` cookie in the workspace's WebView
before it loads. Set `HttpOnly`, `SameSite=Strict`, and `Path=/`. Set `Secure`
on HTTPS. On Apple, wait for the isolated `WKWebsiteDataStore` cookie write
before loading. On Android, write through `CookieManager` and flush before
loading. Do not pass the token to JavaScript. An embedded 401 returns to
native sign-in. Stage 1 keeps the full WebView's separate sign-in.

On switch or forget, run `ClearSiteData` and delete the old origin's token
with `Secrets.Delete`. Keep data for two ports on the same host separate.
Android cookies are host-scoped, so clearing before a switch is mandatory.

## Stage 1 WebView bridge

The full WebView uses these signals and transports:

- The host adds `DexWorkspace/1` to the user agent, followed by
  `DexPlatform/macOS`, `DexPlatform/iOS`, or `DexPlatform/Android`. Web uses
  these tokens for native styles and platform actions. Hosts that support
  the four mobile tabs also add `DexMobileTabs/1` on iOS and Android.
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

## Stage 1 shell

- **Remote workspace recovery:** For a saved remote origin, Dex shows a
  native recovery screen if the initial check or the current workspace view
  fails. **Retry** checks the same origin and opens a new WebView on success.
  It does not save the selection again or clear sign-in data. **Switch
  Workspace** opens the connection form without selecting another workspace.
  If the page is still live during a network interruption, the existing SSE
  streams reconnect. The native host does not reload the page on focus.
- **Apple WebView background:** On macOS, Dex turns off `drawsBackground` and
  sets `underPageBackgroundColor` to clear. The Web page controls whether the
  window material shows through. On iOS, the WebView stays opaque and uses
  `UIColor.systemBackgroundColor` for both backgrounds. Before Web paints on
  Android, the transparent WebView shows the native workspace canvas. The OS
  still owns the Android startup splash.
- **Web shell styles:** Web sets `data-host` before React renders. It uses the
  `DexWorkspace/1` and `DexPlatform` tokens to identify `macos`, `ios`, and
  `android`. A browser or unknown platform reports `web`. When Web detects
  `DexWorkspace/1`, it adds `dex-native` to the root element. `overscroll-behavior: none` prevents rubber-band
  overscroll. Navigation (`nav`), tabs (`role="tab"`), and stock UI buttons
  (`data-slot="button"`) do not allow text selection. Commands and file paths
  in transcript tool-step buttons remain selectable, as do messages, code
  blocks, inputs, and text areas. Browser sessions do not get these styles.
  On iOS and Android, Web also adds `dex-mobile`. This sets a 16px font for
  text fields, increases header touch targets, and hides the Search shortcut
  hint. At narrow widths, Web forms and confirmations open at the bottom.
  The Automation form uses a drawer that supports swipe to close. It keeps
  its presentation when the viewport changes and blocks dismissal while saving.
- **macOS title bar:** Dex puts the window controls in a single 48pt bar. On
  the connection screen, a native drag area reserves space for the controls.
  In a compatible workspace, the controls sit over the Web header. Remote
  sign-in and older remote pages keep the standard macOS title bar. In full
  screen the native drag area and the control inset go to zero. The main
  window has a minimum size of 760 × 520pt.
- **macOS window material:** Dex uses NSGo's `WindowMaterialSidebar`. When the
  host reports that the material is visible, it shows through the Web Shell
  and desktop sidebar. The main pane and narrow drawer stay opaque.
- **macOS application menu:** The Dex, File, Edit, View, and Window menus use
  standard system actions for editing and window control. Use **Switch
  Workspace…** to open the native switcher. Settings, Open Board, Search, and
  Toggle Sidebar require a compatible Shell. Until that Shell is ready, Dex
  disables those items and removes their shortcuts.
- **macOS status item:** Click **Dex** or choose **Show Dex** from its menu to focus
  the main window. Choose **Switch Workspace** to focus the window and open the
  native switcher. Choose **Quit Dex** to request a clean exit.
- **macOS close and restore:** The close button hides the main window and keeps
  the local `inapp` runtime running. Click the Dock icon or the menu bar item,
  or choose **Show Dex**, to restore the window. Press `Cmd+Q` or choose
  **Quit Dex** to exit and clean up the runtime.
- **macOS global shortcut:** Press `Control+Option+Cmd+D` (`ctrl+alt+meta+d`) to
  restore and focus the main window.

## Stage 1 OS services

- **Shell readiness:** The Shell signals readiness after it attaches its event
  listeners and the Bot list request succeeds. Android signals when it installs
  the page token, so the Shell can send readiness again. A page reload, a workspace
  change, or removal of the Shell clears readiness.
- **MCP OAuth:** The host sends `dex-native-oauth` with `true` to the ready
  Shell on macOS, iOS, and Android. The Shell sends `{op: "mcpOAuth", url, nonce}`
  with the start URL and nonce from the workspace API. The host opens the system
  authentication session only for an OAuth start URL on the current workspace's
  server origin or local relay origin. It sends `dex-native-oauth-result` with
  `{nonce, status, error?}` after it checks the callback path and nonce. Status
  is `ok`, `cancelled`, or `error`. A new session cancels the prior one. A
  workspace switch, Shell reset, or app exit also cancels the active session.
- **Merged chrome:** Web sets `chrome: true` in its ready message on macOS.
  Local Web reserves 78px for the native controls before first paint. Remote
  Web waits for `dex-native-titlebar` with `merged: true`. The event supplies
  `left` for the control inset and `material` for sidebar transparency. The
  host sends the current values on readiness and when they change.
- **macOS key-window focus:** `dex-native-window-focus` reports the WebView's
  attached AppKit window on readiness, after attachment changes, and when the
  window becomes or resigns key. The Shell reflects it in `data-window-focused`.
  Quick Ask can take key focus while Dex remains active. An older host or detached
  view leaves the attribute unset. In that case Web uses document focus.
- **macOS Web title bar gestures:** The Web header sends drag and double-click
  requests on mouse-down. Controls, selectable titles, and portals are excluded. A
  local `NSEvent` monitor gives AppKit the original mouse-down for drag, only
  while the left button stays down. The double-click action follows NSGo:
  `Minimize` minimizes the window, `None` does nothing, and other values zoom
  the window.
- **Menu commands:** Web sets `commands: true` in its ready message. On macOS, Dex
  enables the four workspace menu items and sends `dex-native-command-host`
  with `true`. Only after that signal does Web leave `Cmd+K` to the native
  menu. `Ctrl+K` and `Cmd+K` on older hosts still work in Web. Dex sends
  `dex-native-command` with `settings`, `board`, `search`, or `toggleSidebar`.
  The last command toggles the drawer below the Web `lg` breakpoint and the
  sidebar at or above it. These commands do not add routes to the deep-link
  allowlist. Dex does not queue them.
- **Mobile tabs:** On a host with `DexMobileTabs/1`, Web opens `/bots` at `/`.
  The ready Shell sends `mobileTabs: true`. The host sends
  `dex-native-mobile-tabs` with `true` before Web hides the drawer and the
  header on top-level tab pages. The bar has Bots, Board, Integrations, and
  Settings. Board shows up to `99+` items that need attention. Settings opens
  `/settings`, which has the workspace switcher and appearance controls.
  A direct link to a Settings sub-page stays on that page when the host
  takes control of the tabs. Older hosts open Main at `/` and General at
  `/settings`. Older servers and sign-in pages do not enable the native tab bar.
- **Mobile navigation:** The Shell sends `{op: "mobileNav", tab, canGoBack,
  hideTabBar}`. The host hides the bar on detail pages and Settings sub-pages.
  It also hides the bar when a Web overlay or the keyboard is open. In an online workspace, the host
  keeps the WebView above the keyboard. It sends `dex-native-tab` when the
  Owner selects a tab. Android Back closes the native switcher first. In the
  workspace, the host sends `dex-native-back` when `canGoBack` is true. The Shell
  closes one overlay or opens the same parent as the visible Back link. For
  example, Back from Chat opens Bots even if a notification opened Chat from
  Board. A saving dialog takes Back without closing. On a top-level page with
  no overlay, Android performs its default action. On a Settings sub-page,
  the visible Back link and Android Back return to `/settings`.
- **Mobile geometry:** `dex-native-geometry` reports `top`, `right`, `bottom`,
  `left`, and `keyboard` on readiness and when NSGo's measurements change.
  Web exposes the values as `--dex-native-safe-area-{top,right,bottom,left}`
  and `--dex-native-keyboard-height`, in CSS px. These are measurements, not
  CSS padding. Native still sizes and insets the WebView.
- **Native appearance:** The ready Shell sends `{op: "appearance", value}`
  with `light`, `dark`, or `system`. It sends the choice again when the Owner
  changes it or Android installs the page token. Dex applies the choice to
  native chrome and Quick Ask. Web applies the same choice to its palette and
  CSS color scheme. Dex returns to the system appearance when the workspace
  changes, is forgotten, or the WebView resets. The connection screen, native
  app surfaces, and widget accent use generated colors from the
  [Teapot theme](../../apps/web/theme/dex-teapot.json). The widget follows its
  OS surface appearance. System title material and notifications keep OS styling.
- **Notifications:** The first new notice or question requests OS permission.
  Board attention covers open `ask_user` questions in active sessions. It excludes
  archived sessions and automation runs. The native store records questions
  already open at the first load and notifies only for new question IDs.
  `notify_user` covers new notices
  in mounted session streams while the WebView is live and the document is hidden
  or out of focus. It does not replay the initial page of notices. The app icon
  badge follows the Board attention count where the OS supports it.
- **Notification actions:** The system ID contains a workspace tag and a Session
  route. A press focuses the app. It opens the Session only when the tag matches
  the current workspace and the Shell is ready. Dex does not switch workspaces.
- **Share on mobile:** Dex accepts text, links, images, and PDF files. It reads at
  most 10 files and 10 MiB of file data per batch. It adds a note for skipped files.
  On Android, Dex applies this limit when it reads the files for the draft, after
  NSGo copies the files from share URIs to the app cache.
  Dex holds the share for the selected workspace until its Shell is ready. A
  workspace change drops the share. The Shell adds the share to the Main composer
  for the current Bot, or for the default Bot outside Bot routes. On iOS, the share
  extension uses an App Group, and an IPA needs `sign.share_profile`. See
  [iPhone signing](../../apps/native/README.md#build-a-signed-ipa-for-a-physical-iphone).
- **Artifacts on macOS:** A local workspace can open **Quick Look** or **Reveal
  in Finder**. The host checks the Bot artifact directory and the regular file
  before it gives the OS a path. Remote workspaces cannot use these actions.
- **Haptics on mobile:** Dex uses system feedback for connection controls,
  message sends, answers, review approvals, run stops, and Bot navigation.
- **Updates:** Stable Mac and Android releases update themselves from the
  appcasts in the latest GitHub release. Development builds use `-channel none`
  and do not check. See [app update setup](../../apps/native/README.md#configure-app-updates).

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
  and `ask_user` messages from the full WebView.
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
