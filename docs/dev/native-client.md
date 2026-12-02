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
   - The host adds `DexWorkspace/1` to the user agent, followed by
     `DexPlatform/macOS`, `DexPlatform/iOS`, or `DexPlatform/Android`. Web uses
     these tokens for native styles and platform actions.
   - Web opens `dex-workspace://settings`. The host opens the native workspace
     switcher. This does not select a workspace or clear sign-in data.
   - In local mode, the bridge sends HTTP requests to the in-process Dex server
     and returns HTTP responses, including SSE. Apple uses `dex-local://workspace`.
     Android uses `https://local.dex.internal`. Neither opens a TCP listener.
     Remote workspaces use the server origin and do not use the local bridge.
   - Local and remote pages can use the separate `dexHost` OS service bridge.
     WebKit accepts messages only from the main frame at the workspace origin.
     Android puts a new token in the top document at that origin after each load.
     Android accepts messages only with the live WebView and its current token.
     The host uses named JSON events to return data. Only local workspaces can
     use `dexLocal` or the native `eval` command.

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

## Phase 2: OS services

- **Shell readiness:** The Shell signals readiness after it attaches its event
  listeners and the Bot list request succeeds. Android signals when it installs
  the page token, so the Shell can send readiness again. A page reload, a workspace
  change, or removal of the Shell clears readiness.
- **Notifications:** The first new notice or question requests OS permission.
  Board attention covers open `ask_user` questions in active sessions. It excludes
  archived sessions and automation runs. Dex does not notify for questions already
  open at the first Board load. Dex notifies when the window is not in focus, the
  document is hidden, or a different route is open. `notify_user` covers new notices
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
- **Updates on macOS:** Only a self-managed build shows **Check for Updates…**.
  Use `nsgo keygen` to create the signing keys. Set `updates.key` to the public key
  and provide the secret key in `NSGO_UPDATES_KEY` for a `-channel direct` release.
  See [macOS update setup](../../apps/native/README.md#configure-macos-updates).

The macOS title bar stays separate. Before a merge, the design must keep the
Web sidebar clear of the title bar controls and define a window drag area.

## Phase 3: Optional

- Add a separate native Quick Ask panel with `desktop.OpenPanel` and
  `nsgo/ui/chat`. Use the Dex HTTP APIs for its workspace data.
- Show long-running task status in iOS Live Activities and widgets with
  `nsgo/widget`.
