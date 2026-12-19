# Dex Design System

[Dex Design System](../../DESIGN.md) defines the visual rules for the shared
workspace and its native surfaces. This guide maps the work to source files
and shows which checks each host can run.

## Starting point

- [Web foundation](../../apps/web/components.json): shadcn base-luma, Radix gray,
  Base UI, Tailwind v4, and Lucide. [Page layout](../../apps/web/src/components/page.tsx)
  uses `FramedPage` and `MainPane`. [Theme JSON](../../apps/web/theme/tokens.json)
  generates the [Web colors](../../apps/web/theme/tokens.gen.css) and the
  [native colors](../../apps/native/internal/theme/tokens_gen.go).
- [Modal](../../apps/web/src/components/dialog.tsx) checks for a pending
  save and handles native Back. The Automation form uses `AdaptiveOverlay`:
  Dialog on desktop and Drawer on narrow screens. A form keeps its chosen
  presentation until it closes.
- [Transcript](../../apps/web/src/components/bot/transcript.tsx) groups tools
  under fixed labels. Commands, arguments, and OAR titles stay in the trace.
  The transcript fetches full output when the Owner opens a step.
  [Session](../../apps/web/src/routes/session.tsx) owns the live announcement.
  [Board](../../apps/web/src/routes/board.tsx) separates Needs you, Updates,
  and Tasks. [Result rows](../../apps/web/src/components/board-results.tsx)
  use server read state and group runs by Automation. Board can dismiss one
  group or all updates, or select exact runs for read and done actions.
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

1. **Design rules.** Both `AGENTS.md` files link to the visual rules and the
   [Dex Design checklist](../../.agents/skills/dex-design/SKILL.md). Git tracks
   the checklist with this project. The installer handles only the ignored
   upstream skills.
2. **Theme and host.** Edit `tokens.json` and run `mise run generate theme`
   to update Web CSS and native sRGB tokens. `mise run generate --check theme` checks
   both artifacts without rewriting them. `styles.css` owns shared layout.
   The [native client contract](native-client.md#phase-2-os-services) defines
   the platform, focus, geometry, and appearance signals.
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
   for search. Keep OS styling and the existing permission and routing behavior
   in `notifications.go`.
4. **Browser review.** Extend `apps/web/scripts/screenshots.mjs` and the
   existing browser tests under `apps/web/tests/`. Run the same synthetic
   fixtures against the unchanged base and the revised UI. Capture empty chat,
   long Chinese and English, tools open and closed, and Board selection in
   light and dark. Use 1440 × 900 with `data-host=macos` and 390 × 844 with
   `data-host=ios`. Report a missing base control as absent. Review each
   image, correct the layout, and take it again. Keep PNGs and run reports
   out of Git. Add user interaction tests before changing behavior. Run the
   [verification tasks](../../.agents/rules/verification.md).

## Browser capture

Run `mise run dev:screenshots -- --design <out-dir> [<before-dir>]` for the
simulated-host matrix. Run the same driver on the base and the branch. For a
base without the driver, copy only `.mise/tasks/dev/screenshots` and
`apps/web/scripts/screenshots*.mjs` into an isolated baseline build. Do not
change its application source. The task checks the loopback server's temporary
data path and uses a fresh faux workspace. It captures 20 PNGs at DPR 1:
1440 × 900 (`DexPlatform/macOS`) and 390 × 844 (`DexPlatform/iOS`), both modes,
five cases per mode. With `<before-dir>`, it also writes four comparison sheets.

The capture driver acknowledges the native title bar and mobile tabs through
the existing ready bridge. Chromium does not draw the native tab bar, traffic
lights, or window material. The baseline can lack `data-host` and run selection;
do not fabricate them. `browser-evidence.json` records the actual viewport,
image dimensions, controls, keyboard focus, and rendered contrast samples.
Each run checks a minimum 4.5:1 contrast ratio on the Board action and the
running session's metadata. Desktop runs also check the action on hover.
The driver locates the seeded session by its link and reads the text that
contains its state. The default screenshot task takes seven ordinary Web views.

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

On Linux, run `mise run dev:screenshots`, `mise run check web`,
`mise run build web`, `mise run check go`, and `mise run check native`.
Run `mise run e2e` for Web interaction changes. Netcup has no Apple runner
or SSH access to one. It also has no Android SDK or device.

| Host         | What to verify                                                                                                                                              |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Netcup Linux | Chromium checks layout and behavior in simulated hosts. The native task cross-vets Darwin arm64. A Go cross-vet for Android does not check Java or the APK. |
| macOS        | Run `mise run check apple`. Check Quick Ask focus, traffic lights, full screen, drag, and appearance.                                                       |
| iOS          | Use Xcode and an iOS device or simulator. Check safe areas, keyboard, zoom, selection, swipe, and VoiceOver.                                                |
| Android      | Run `mise run build android` with SDK 35. Check safe areas, keyboard, Back, selection, swipe, and TalkBack.                                                 |

## Design lint gates and preview

Statically decidable rules from [DESIGN.md](../../DESIGN.md) §3 are enforced
by `.mise/scripts/check-design-lint.mjs`, wired into
`.mise/scripts/check-web` (Web) and `.mise/scripts/check-native-colors`
(native Go), so `mise run check`, the pre-push hook, and PR CI run identical
rules and a violation fails with file, line, reason, and the compliant
replacement. The checker reads radii and durations from
`apps/web/theme/tokens.json`. PostCSS parses declarations and `@apply`.
TypeScript parses JSX styles and class strings, including shared primitives.
Run `node .mise/scripts/check-design-lint.mjs --self-test` for all positive
and negative fixtures. The native job runs `--self-test-native` without
Web dependencies. Rendered rules (actual sizes, alignment, focus,
dynamic type, reduced motion) belong to the browser contracts below, and
subjective visual judgment to screenshots on real devices.

| Rule domain                | Checker / test                                                                   | Platforms                     | Not covered by automation                           |
| :------------------------- | :------------------------------------------------------------------------------- | :---------------------------- | :-------------------------------------------------- |
| Color sources (Radix only) | check-css-colors, check-native-colors (pre-existing #741 gates)                  | Web, native Go                | —                                                   |
| Font size/weight/leading   | design lint (arbitrary values, CSS literals, native FontSize/FontWeight)         | Web, native Go                | Hierarchy choice per screen (screenshot review)     |
| Spacing/sizing/radius grid | design lint (4px grid, px/rem; native Pt grid + token radii)                     | Web, native Go                | Optical alignment (browser contracts + screenshots) |
| Motion duration/easing     | design lint (duration tokens, named easing, zero to disable)                     | Web                           | Native animation feel (device review)               |
| Component/state bypass     | design lint (inline styles, hand-set emphasis, raw status classes via check-web) | Web                           | Screen-level accent count (browser contract)        |
| Focus visibility           | design lint (outline-none pairing) + browser contract (tab to a ring)            | Web/Chromium                  | VoiceOver/TalkBack order (devices)                  |
| Reduced motion             | browser contract (emulated media)                                                | Web/Chromium                  | iOS/Android system Reduce Motion (devices)          |
| Hierarchy floors           | browser contract (title tier, layers, accent ≤1, touch targets)                  | Web/Chromium, simulated hosts | Native shell hierarchy (device screenshots)         |

The development-only preview lives at `/design-preview` in the dev server
(`mise run dev:web` or the Vite dev server); production builds answer
not-found, which the browser contract asserts. It composes the shipped
primitives (`Button`, `StatusBadge`, inputs, `BotAvatar`, page frames) with
fixed specimens for colors, type, spacing, radii, shadows, controls,
business rows, and a core page composition, and switches Light/Dark and
Pointer/Touch through the same `.dark` / `.dex-mobile` mechanisms the hosts
use. It is a review instrument, not a shipped route.

## Platform ownership and navigation

Adobe Spectrum 2 owns Web components, spacing, density, and component states. Apple HIG owns the macOS, iPhone, and iPad shell. Material 3 owns the Android shell, including Back and system navigation. Radix semantic tokens in `apps/web/theme/tokens.json` own Dex colors on every host. Platform accessibility requirements and WCAG win over upstream visual defaults, and Dex exceptions are recorded in `DESIGN.md`.

Mobile Web keeps Bots, Board, Integrations, and Settings as the four product entry points. iPhone uses HIG tabs and sheets. iPad switches to a docked split layout at the Pad tier. Android uses Material navigation and Back. macOS keeps native title bar and menu ownership. The embedded Web canvas never duplicates shell chrome.

See [Stitch project record](../design/stitch.md) for project ID, screen versions, color checks, and the required generation, screenshot, and real-device order.

## Cross-platform kernel and Shell boundary

The shared kernel carries product state, `ActionID`, and `NavigationContract` (`route`, optional `overlay`, and `canGoBack`). `HostCapabilities` carries host services such as URL opening, sharing, and haptics. A ShellAdapter executes actions. Components consume the capability object and never inspect platform names.

Web owns browser routes. iPhone and iPad own touch chrome, safe-area layout, and Back. Android owns system Back. macOS owns window chrome, menu commands, and external URLs. Back dismisses an overlay before it changes the route. Missing capabilities and unknown Action IDs are explicit failures.
