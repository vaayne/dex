# iPhone HIG audit

Date: 2026-12-19\
Scope: native iPhone workspace shell, chat session, composer, attachment input, and shared responsive shell.

## Findings and fixes

| Page                    | Current state                                                                          | HIG basis                                                                             | Priority | Resolution                                                                                                                                             | Verification                                        |
| ----------------------- | -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------- |
| Workspace root          | iPhone uses a four-item top-level tab bar for Bots, Board, Integrations, and Settings. | Tab bars expose top-level areas.                                                      | P1       | Keep the tab bar on phone. Use the compact sidebar only on wider touch layouts.                                                                        | Native shell tests and iOS smoke navigation         |
| Main chat               | Earlier header could expose both Bots and Main as stacked navigation labels.           | A navigation bar should show one clear title and use standard back navigation.        | P0       | iPhone Main chat now renders one title in the header. The bot switch remains an accessible menu.                                                       | route-header and bot-header-menu UI tests           |
| Child session           | Bot and session names could compete for the title area.                                | Navigation hierarchy must be legible at phone width.                                  | P0       | The session title is the single visible title. Back returns to the parent session or Main. VoiceOver keeps the bot name in the control label.          | Session route tests and iOS smoke                   |
| Header actions          | Activity could compete with the title and navigation controls.                         | Toolbar actions should be grouped, limited, and placed on trailing.                   | P1       | Activity is represented by the attention badge on the top-level Board tab. Chat actions stay trailing and are limited to the primary action set.       | Board badge tests and iPhone screenshots            |
| Composer                | Composer actions need stable grouping and touch targets.                               | Controls need separation, minimum hit areas, and a clear primary action.              | P1       | Composer uses the expanded mobile layout, 44pt touch targets, and grouped attachment/send controls.                                                    | Composer integration tests and iOS smoke            |
| Attachment sheet        | iOS attachment input needs a system-like choice of source.                             | A single-page sheet places Cancel as the cancel action and keeps choices explicit.    | P0       | iPhone presents a cancelable Add Attachment sheet with Photo Library, Choose Files, and Cancel. Cancel resolves the WebKit input with an empty result. | TestIOSAttachmentInputOffersPhotosAndFiles          |
| Attachment picker       | Photo picker results have no durable file paths.                                       | Picked content must remain available to the receiving input.                          | P1       | Picked images are copied to temporary files with sanitized, unique names before WebKit receives paths.                                                 | Picker integration test                             |
| Sidebar and safe area   | Phone has limited horizontal space.                                                    | Sidebars may be replaced by a compact tab bar. Content must respect safe-area insets. | P1       | Phone uses tabs. Touch tablet keeps a 320pt docked sidebar. Shell layout retains safe-area padding.                                                    | Responsive shell tests and simulator smoke          |
| Accessibility           | Header and action controls need semantic labels.                                       | VoiceOver needs stable labels and Dynamic Type-compatible text.                       | P1       | Header controls expose labels, titles use truncation, and text styles use the shared type scale.                                                       | Accessibility review in simulator                   |
| Appearance and rotation | UI must survive Light/Dark and portrait/landscape changes.                             | HIG requires legible contrast and adaptive layouts.                                   | P1       | Shared theme colors and width tiers drive layout. Landscape avoids initializing the tab bar before its first measured layout.                          | Light/Dark simulator screenshots and rotation smoke |

| Settings | Narrow screens can expose both horizontal section tabs and a bottom tab. | Use one clear hierarchy for top-level navigation and pushed detail pages. | P1 | Keep the bottom tab for the Settings root and use the grouped index with pushed General, Providers, Runners, and About pages. Remove competing horizontal navigation as the phone path is consolidated. | Root and each pushed page in simulator, Dynamic Type, rotation, and dark mode. |
| Board task detail | Header can contain sidebar, Back, long title, task badge, and More at once. | Keep one navigation level, one clear title, and place secondary actions in More. | P1 | Treat the task key as part of the title, keep standard Back, retain one trailing primary action, and group status, owner, delivery session, and destructive actions below the header. | Board task screenshots and VoiceOver traversal. |
| Session entry | iPhone has no persistent sidebar. Existing sessions must remain discoverable from the Bot context. | Navigation must expose a clear destination with a standard back path and accessible touch target. | P0 | Keep All Sessions in the Bot title menu on Main, Bot settings, and child-session headers. The menu item opens the filtered Sessions page. The existing native regression test verifies the route at 393pt and 1120pt widths. | TestUserOpensSessionsOnBoardAndChatAtPhoneAndDesktopWidths, VoiceOver label review, and iPhone screenshot. |

## Verification record

- go test ./apps/native/... — run before review.
- go test ./apps/native/internal/webview/... — covers the iOS attachment Sheet and file handoff.
- gofmt -w and git diff --check — run before review.
- iOS simulator smoke script — run when an Xcode simulator runtime is available. The script exports named Light/Dark, main page, session, and attachment screenshots.
- Physical iPhone validation — unavailable in this environment. Hardware behavior remains a release checklist item.
- Simulator validation on the default Netcup Runner was attempted with `xcrun simctl list runtimes` and `xcrun simctl list devices available`. That Runner has no `xcrun` binary.
- The available MacBook Runner has Xcode, iOS 26.5 runtimes, and booted disposable devices. It built the Apple app successfully. The QA fixture then failed before readiness because its Caddy child exited while waiting for `http://127.0.0.1:19187/api/health` and cleanup reported `kill: (35528) No such process`. Without a live fixture, `run-ios.sh` cannot authenticate the app or export screenshots.
- This is a reproducible environment blocker. The required recovery is to fix or rerun the fixture on the MacBook Runner, then invoke `QA_IOS_ONLY=all bash apps/native/uitests/run-ios.sh ...` with the generated fixture values.

## Screenshot evidence

The iOS UI test runner writes screenshots from the disposable simulator to its result bundle. Expected named evidence includes:

- 10-main-light
- 10-main-dark
- 11-session
- 15-attachment-picker

The PR should attach the exported PNG files when the simulator run is available.
