# Native client

## Ownership

| Layer                       | Owns                                                                                                                                       |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Web React (`apps/web`)      | All workspace UI: Sessions, chat, Timeline, files, Skills, schedules, Bots, and Settings.                                                  |
| NSGo native (`apps/native`) | OS lifecycle, the connection screen and workspace switcher, the local `inapp` runtime, isolated WebViews, and desktop and mobile services. |

Web, macOS, iOS, and Android use the same workspace UI. The native host uses
`WKWebView` on macOS and iOS and `WorkspaceView` on Android. See
[Native app setup](../../apps/native/README.md) for storage, builds, and signing.

## Boundaries

1. **Split by window or surface.** Use native controls for the connection
   screen, the tray menu, and a future floating Quick Ask panel. Use only the
   WebView for the workspace UI. Do not put native controls on a workspace page.
2. **Keep the Web and native contract small.** Use these signals and transports:
   - The host adds the `DexWorkspace/1` user-agent token. Web reads it to apply
     native shell styles and show **Switch Workspace**.
   - Web opens `dex-workspace://settings`. The host opens the native workspace
     switcher. This does not select a workspace or clear sign-in data.
   - In local mode, the bridge sends HTTP requests to the in-process Dex server
     and returns HTTP responses, including SSE. Apple uses `dex-local://workspace`.
     Android uses `https://local.dex.internal`. Neither opens a TCP listener.
     Remote workspaces use the server origin and do not use the local bridge.

Do not copy React state into the native host. Keep active Session lists, draft
input, and streaming tokens in Web. The local bridge carries HTTP, not UI state.

## Phase 1: Current

- **Apple WebView background:** Dex sets `underPageBackgroundColor` once when
  it creates the WebView. It uses `NSColor.windowBackgroundColor` on macOS and
  `UIColor.systemBackgroundColor` on iOS. On iOS, it also sets `backgroundColor`
  to the same color. This matches the initial system appearance before the page
  paints.
- **Web shell styles:** When Web detects `DexWorkspace/1`, it adds `dex-native`
  to the root element. `overscroll-behavior: none` prevents rubber-band
  overscroll. Navigation (`nav`), tabs (`role="tab"`), and stock UI buttons
  (`data-slot="button"`) do not allow text selection. Commands and file paths
  in transcript tool-step buttons remain selectable, as do messages, code
  blocks, inputs, and text areas. Browser sessions do not get these styles.
- **macOS menu bar:** Click **Dex** or choose **Show Dex** from its menu to focus
  the main window. Choose **Switch Workspace** to focus the window and open the
  native switcher. Choose **Quit Dex** to request a clean exit.
- **macOS close and restore:** The close button hides the main window and keeps
  the local `inapp` runtime running. Click the Dock icon or the menu bar item,
  or choose **Show Dex**, to restore the window. Press `Cmd+Q` or choose
  **Quit Dex** to exit and clean up the runtime.
- **macOS global shortcut:** Press `Control+Option+Cmd+D` (`ctrl+alt+meta+d`) to
  restore and focus the main window.

## Phase 2: Planned

- Show system notifications for `notify_user` and `ask_user`. Open the Session
  when the Owner clicks the notification.
- Add macOS automatic updates with `nsgo/updater`.
- Send shared text, links, and files into Dex with the mobile Share Extension
  (`mobile.OnShared`).
- Add **Reveal in Finder** and Quick Look for macOS artifacts.
- Add mobile haptics with `mobile.PlayHaptic`.
- Merge the macOS title bar with `desktop.SetTitleBar` after the design covers
  the Web sidebar safe area and window dragging.

## Phase 3: Optional

- Add a separate native Quick Ask panel with `desktop.OpenPanel` and
  `nsgo/ui/chat`. Use the Dex HTTP APIs for its workspace data.
- Show long-running task status in iOS Live Activities and widgets with
  `nsgo/widget`.
