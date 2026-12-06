# Teapot Precision

Teapot Precision applies one warm taupe theme to the workspace and the native
surfaces around it. Use high-contrast text and one sage accent for primary
actions and focus. Use status colors for status. Keep one workspace UI
across all hosts.

## Starting point

- [Web foundation](../../apps/web/components.json): shadcn base-luma, taupe,
  Base UI, Tailwind v4, and Lucide. [Page layout](../../apps/web/src/components/page.tsx)
  uses `FramedPage` and `MainPane`. [Theme JSON](../../apps/web/theme/dex-teapot.json)
  and [Web CSS](../../apps/web/src/styles.css) repeat palette values. Native
  [theme](../../apps/native/theme.go), [Android launch colors](../../apps/native/android/WorkspaceView.java),
  and [widget accent](../../apps/native/widgets.go) have separate literals.
- [Modal](../../apps/web/src/components/dialog.tsx) already checks for a
  pending save and handles native Back. At small widths it moves the same
  Dialog to the bottom. It has no swipe to close.
- [Transcript](../../apps/web/src/components/bot/transcript.tsx) groups tools,
  shows a running command in collapsed rows, and fetches full output on open.
  [Session](../../apps/web/src/routes/session.tsx) owns the live announcement.
  [Board](../../apps/web/src/routes/board.tsx) separates Needs you, Updates,
  and Tasks. [Result rows](../../apps/web/src/components/board-results.tsx)
  use server read state and group runs by Automation. Board can dismiss one
  group or all updates. There is no selected subset.
- The [native client](native-client.md) owns the connection screen, OS chrome,
  and Quick Ask. The [host bridge](../../apps/web/src/lib/native-host.ts)
  uses user agent tokens for platform identity and a ready signal for OS
  services. Keep workspace data in the Web UI and pass only the OS service
  messages to the host.

The stock Chromium baseline shows readable Chinese and English at both widths.
Chat already aligns the reply and composer. Keep that alignment when making
room for long text. Board already uses ruled rows. Give attention rows a clear
priority before adding more decoration. The stock Board fixture shows Tasks;
it does not demonstrate read state or selection.

## File map and change order

1. **Design rules.** Put the visual rules in `DESIGN.md`. Put review steps in
   `.agents/skills/dex-design/SKILL.md` and link them from both `AGENTS.md`
   files. The skill is private to this project; the installer handles only
   the ignored upstream skills. Cover alignment, extreme states, keyboard and
   focus, chat and tools, Board, Quick Ask, and connection states. Use system
   sans with tight headings. Reserve JetBrains Mono for commands, tool
   arguments, logs, code, and timestamps. Use tabular figures for aligned
   numbers, compact desktop controls, and 44 × 44 CSS px mobile targets.
2. **Theme and host.** Add mise generation and drift tasks. Generate Web CSS
   and `apps/native/internal/theme/tokens_gen.go` from `dex-teapot.json`.
   Keep `styles.css` responsible for shared layout. Use `background`, `card`,
   and `popover` for the canvas, surface, and elevated layer. Use quiet 1 px
   borders. Do not add nested cards, decorative gradients, or token aliases.
   Use the stock font and radius scales. Do not add palette utilities, raw
   colors in components, arbitrary pixel sizes, or lint exceptions. Update
   `workspace-settings.tsx`, `native-host.ts`, `host.go`, and the WebView
   adapters for `data-host`, `data-window-focused`, and native inset and
   keyboard variables. Apply the same light, dark, or system appearance to
   the host and WebView. Keep the transport and origin checks. Update the
   native client contract with bridge changes.
3. **Interaction.** Add `AdaptiveOverlay` at `components/dialog.tsx`. Keep
   Dialog and anchored Popover where they fit on desktop. Use the installed
   Base UI Drawer for a mobile sheet through the existing UI wrapper. Keep
   focus return, Escape, Back, pending saves, touch scroll, and reduced motion.
   In `transcript.tsx`, keep `running`, `done`, and `error` from the API. Show
   running, failed, completed collapsed, and completed expanded states.
   Change paragraph spacing without masking live output or announcements.
   Keep the shared page frame and transcript-to-composer alignment.
   In `board.tsx` and `board-results.tsx`, present attention as inbox rows on
   `/board`. Use existing unread results, time, visible focus, and keyboard
   controls. Batch-select only results with existing read and dismiss actions.
   Leave question answers and Task approval as individual actions. Keep cmdk
   for search. Use generated values in `theme.go` for `main.go`, `desktop.go`,
   `mobile.go`, and `quickask.go`, and replace the widget accent literal.
   `core.Notification` has no color field. Keep system styling and the existing
   permission and routing behavior in `notifications.go`.
4. **Browser review.** Extend `apps/web/scripts/screenshots.mjs` and the
   existing browser tests under `apps/web/tests/`. Run the same synthetic
   fixtures against the unchanged base and the revised UI. Capture empty chat,
   long Chinese and English, tools open and closed, and Board selection in
   light and dark. Use 1440 × 900 with `data-host=macos` and 390 × 844 with
   `data-host=ios`. Report a missing base control as absent. Review each
   image, correct the layout, and take it again. Keep PNGs and run reports
   out of Git. Add user interaction tests before changing behavior. Run the
   [verification tasks](../../.agents/rules/verification.md).

## Host geometry and focus

NSGo 0.4.0 exposes `desktop.TitleBar`, `Env.SafeArea`, and `Env.KeyboardHeight`.
The native root already applies the mobile safe area and resizes the WebView
above the keyboard. Send real host measurements through the ready bridge.
CSS must not add padding for space the host already reserves. Older hosts
continue to use the WebView viewport. Leave zoom and content selection available.
Limit long-press and double-tap rules to controls.

Keep the first-paint 78 px inset for local macOS pages and the ready handshake
for remote pages. Keep controls, selectable text, and portals out of drag
regions. `Window.Focus()` changes focus; it does not report focus. On macOS,
`Env.Lifecycle()` uses app activation for visible windows, so Quick Ask can
become key without changing that value. Use AppKit key-window state if the
bridge reports native focus. Use document focus for a browser fallback. Do not
report a guessed native measurement or focus state as real.

## Verification matrix

On Linux, run `mise run dev:screenshots`, `mise run check:web`,
`mise run build:web`, `mise run check:go`, and `mise run check:native`.
Run `mise run check:e2e` for Web interaction changes. Netcup has no Apple runner
or SSH access to one. It also has no Android SDK or device.

| Host         | What to verify                                                                                                                                              |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Netcup Linux | Chromium checks layout and behavior in simulated hosts. The native task cross-vets Darwin arm64. A Go cross-vet for Android does not check Java or the APK. |
| macOS        | Run `mise run apple:test`. Check Quick Ask focus, traffic lights, full screen, drag, and appearance.                                                        |
| iOS          | Use Xcode and an iOS device or simulator. Check safe areas, keyboard, zoom, selection, swipe, and VoiceOver.                                                |
| Android      | Run `mise run android:build` with SDK 35. Check safe areas, keyboard, Back, selection, swipe, and TalkBack.                                                 |
