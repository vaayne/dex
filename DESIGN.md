# Dex Design System

This document defines the visual direction, design roles, and cross-platform
review criteria for `dex` across Web (`apps/web`) and native clients
(`apps/native` on macOS, iOS, and Android via `nsgo`).

## Mandatory UI principles

Every interface on Web, macOS, iOS, and Android must follow
all ten rules. Apply them to every screen, component, and interaction state.
Designers, implementers, and reviewers must check each rule before approval.

1. **No colored left borders**. Use a background tint and text weight to show selection.
2. **Delete extra text**. Remove captions that repeat the title or action.
3. **Never nest modals**. Replace the current view or show the next step inline.
4. **Write plain copy**. Name the action and its result in familiar words.
5. **Critique it, then delete more**. Review the design before handoff. Remove anything the user does not need to act or understand the result.
6. **Badges are for exceptions**. Use plain text for routine states. Reserve badges for exceptions that need attention.
7. **No layout shift**. Reserve space for content as it loads. Keep controls in place during updates.
8. **Make the full row clickable**. Give each actionable row one primary target. Keep secondary controls independent and keyboard accessible.
9. **Study real apps**. Compare the same task in a shipping app on the target platform. Check how it handles loading, errors, and recovery.
10. **Use one skeleton**. Use one shared skeleton pattern. Match the final layout and avoid separate loaders for each field.

## Platform contracts

- [Web client contract](docs/dev/web.md) for routes, state, and host handshakes.
- [Web UI rules](apps/web/AGENTS.md) for shadcn/Base UI and lint guards.
- Native shell handshakes and phone navigation: [docs/dev/native-client.md](docs/dev/native-client.md)
- Interactive reference-only proposal (in-memory mock, not normative over
  shipped routes): [docs/design/prototype.html](docs/design/prototype.html)

## 1. Information architecture

`dex` uses a **Bot-First, Board-Auxiliary** mental model with full capability
parity across Desktop and Mobile.

- **Primary workspace — Bots**: Each Bot is an autonomous workspace with its
  own identity (`BotAvatar`), Main view (`/b/$botId`), Session tree
  (`/b/$botId/s/$sessionId`), Automations, and settings.
- **Auxiliary control tower — Board**: `/board` aggregates cross-bot tasks and
  attention. Shipped Board links open `/board/$taskKey` (and automation run
  sessions at `/b/$botId/s/$sessionId`). Proposal patterns in `docs/design/prototype.html`
  explore tighter lane grouping and session jump flows without overriding
  existing routes.
- **Progressive disclosure**: Keep the main pane calm. Place secondary context
  (Bot metadata, raw tool traces, full diffs) in on-demand drawers or overlays
  rather than crowding the default view.

## 2. Visual direction

Dex uses **Warm Editorial Atelier (暖窑茶室)**. In Light mode, Radix
`gold` gives the workspace warm paper and linen tones. In Dark mode,
`goldDark` gives it roasted walnut and warm charcoal tones. Radix `goldA` and
`goldDarkA` supply translucent layers. Tomato gives primary actions and
selection a fired-clay color. Amber marks attention, crimson marks errors
and danger, jade marks success, and blue marks unread activity.

**Type.** Use Newsreader Variable (`opsz` + `wght`) for display headings,
Geist Variable for the UI and body text, and Geist Mono Variable (with
slashed zero via `font-feature-settings: "zero" 1`) for code and IDs.
Metric-adjusted fallback faces (`Geist Fallback`, `Newsreader Fallback`)
reduce layout shift while web fonts load. See §5 for the display roles and
CJK fallbacks.

**Surfaces and layering.** Use `sidebar` for the workspace ground, `card`
for the main canvas, `background` for recessed wells, and `popover` for raised
single-layer cards and floating overlays. On desktop (1024px and above with a
fine pointer) in both browsers and macOS desktop hosts, inset the main canvas
and apply `rounded-3xl` and `shadow-pane`, with macOS local vibrancy keeping
the outer shell and sidebar transparent behind the raised canvas. Mobile and
touch hosts use a full-bleed canvas. Group in-flow content with a single-layer
`InsetCard` / `Panel` (`rounded-dex-group border border-border bg-popover
shadow-inset-card`) rather than nested outer tray shells. Use a surface step,
hairline, and role-specific shadow to show the layers. Give each core screen a
display-tier title (at least 24px at weight 560 or higher) and two distinct
background layers. Below 640px, use one centered page title in the 56px header
and hide the content heading visually.

**Actions and selection.** Use a vertical tomato gradient on primary buttons.
Use a tomato tint and dark tomato ink for current sidebar rows. Use a warm
neutral well for hover. Reserve the accent variant for one action per screen
or modal context. Apply skins in `apps/web/src/styles.css` through
`[data-slot]` and `[data-emphasis]`. Keep the stock primitives in
`apps/web/src/components/ui/*.tsx` intact.

**State and avatars.** Use step-9 dots and step-3 tints for status. Keep the
text or shape that identifies each state. Give Bloub Bot avatars 32px in the
desktop sidebar (expanded and icon rail), 28px in the desktop Chat header,
20px inline in compact metadata, and 40px on touch hosts. When an animated
Bloub avatar in the sidebar displays `thinking` for a running Bot, omit the
redundant right-side `Running` text and green dot while preserving the
accessible label (keep a subtle dot fallback for uploaded images or
`prefers-reduced-motion`).

**Motion.** Entrances use the rise-in (`dex-rise-in`): opacity and blur settle
while rising 8px over 1100ms on the strong ease curve, staggered where lists
arrive together. Working state uses the ring spinner (`dex-spinner`): 15px
(optical glyph size, not a font size),
2px track in the border color, loaded quadrant in metadata ink, 0.9s linear.
Both stop under `prefers-reduced-motion`.

### Layout baseline

Rows of the same role share one layout: pin both ends, then give the title
the remaining width, so status, counts, and actions never move the title
start. Layout spacing uses the Spectrum 2 spacing tokens (1 / 2 / 4 / 6 / 8 /
12 / 16 / 20 / 24 / 32 / 40 / 48 / 56 / 64 / 80 / 96): smaller values express
tighter relationships, larger values more independence. Two Tailwind
half-steps (10px and 14px) remain as Dex component steps inside components
(E9), and component sizes keep the documented Dex measures (E7). Desktop measures in CSS px, native in platform
logic units. Type tiers: desktop body 14, chat body 14, auxiliary 12–13,
content page titles 30/560 at −0.03em, section titles 18/560. Light and dark
share layout and weights. Group with weight, size, and whitespace — do not
repeat the same grouping with extra borders. Narrow Web keeps the body tier
and gives navigation controls at least 44px. The native touch tier keeps its
generated metrics (34/700 tab-root title, 17 body, 15 detail, 13 section,
12 caption, 52px minimum rows, 44×44 targets); rows may grow or wrap when
text enlarges, never crop focus or body text.

### Sidebar, Chat, Board, and Settings geometry

**Sidebar and drawer.** Keep Workspace links in this order: Board, Artifacts,
Integrations. Keep Search, the Bots list with live status, and the footer
with Quota, workspace switching where available, and Settings. On desktop,
expanded rows share 8px side padding, a 28px first column, and a 10px column
gap (36px height for Workspace, Quota, and Settings rows; 40px height for Bot
rows so 32px Bloub avatars breathe). The full-width `Search ⌘K` control sits
directly above Board in the same alignment grid so macOS traffic lights never
crowd it. Body text starts 54px from the sidebar's inner edge at every sidebar
width (180–380). All Web windows, including installed apps, share
one two-state left sidebar: full expanded or completely hidden (`0px`, toggled
with `⌘B` or the header `Show sidebar` / `PanelLeft` button, with no 52px icon
rail). Wide windows (`>= 1024px`) dock the resizable sidebar; narrower Web windows start collapsed at `0px` and open the exact
same sidebar content in an overlay drawer. Center icons, provider logos, and Bot
avatars in the first column. Style the footer Quota entry as a lightweight borderless
navigation row (`rounded-dex-field`, matching Settings) showing the current provider's
full name and single tightest window summary (hiding the period prefix below
208px) or `Quota` with a status dot when no provider is scoped. Keep at least
44px touch targets on coarse-pointer hosts. Anchor the footer below the
scrolling Bots list. Keep Session navigation out of the left sidebar.

**Session rail and Session Switcher.** On wide desktop and tablet Chat
(`1024 px` or wider with a main stage beside the left sidebar at least
`840 px` wide, regardless of pointer type), show a 320 px right Work sidebar by default beside the inset
`.dex-main-pane` card, matching the outer left sidebar and macOS vibrancy
surface. Use the same separator on both Web sidebars. Drag the left edge of Work
to set its width from 280 to 480 px. Keep at least 512 px for Chat. Save each
width separately and restore it when space permits. Double-click to reset.
Narrow desktop and tablet windows open Board as a right slide-over drawer from
the header `Board` button or `⌘⌥B`; wide desktop keeps the `PanelRight` rail
toggle button (beside `Remote desktop` when available) with no `More` menu.
Phones keep a single trailing `More (…)` trigger on Chat whose minimal menu
holds only `Board` (opening the shared `SessionRail` bottom sheet, which owns
`+` New task/session and `Back to Main`), `Settings` (accessible name
`Bot settings`, with unsaved-draft dot and `Automations` inside Bot settings),
`Artifacts` (also available from global Settings with phone tabs), and `Desktop` /
`Hide desktop` (accessible name `Remote desktop` / `Hide remote desktop`) only
when the effective Runner is online/available (including `local`) or already
open. Legacy native phone `/bots` rows stay clean without per-row settings gears (desktop
`/bots` keeps its settings gear).
Pointer Web and macOS Chat show work across Bots in both the docked rail
and the drawer at any width. Omit the Bot filter and its space. Keep the Bot choice
on the full Board and in phone and tablet Chat. Search matches Tasks and
Sessions. Desktop Chat uses the current listed Bot for new Sessions and as
the default Task assignee. Disable creation until that Bot is available.
Keep Main chat in the Bot navigation. Group work by pins, decisions, activity, and recent history.
Show five recent roots first. Show 30 roots on the first expansion, then double the limit. Show all search matches. Keep the Bot avatar on each row.
Preserve the filter, child expansion, and scroll position across navigation.
Collapse or expand the rail from the header `PanelRight` / `Board` toggle or
`⌘⌥B`; a collapse releases the full width and the explicit local choice survives
reload. A narrow window, another right panel, or less than 840 px for the stage
yields the docked rail without changing that choice. The standalone `/board`
page stays shared across desktop and mobile as the Task and Attention board
without an extra Sessions list.

Use the Session Switcher dialog for global search and phone Chat. Open it from
the sidebar or `⌘K` to search all Bots, Sessions, and workspace pages. Use
`⌘J` to open it with the current Bot, and the Chat title trigger on phone
layouts. Use All bots on pages outside a Bot. Direct shortcuts switch Bots
(`⌘1`–`⌘9`) and visible Work roots (`⌘⌥1`–`⌘⌥9`). Holding
`⌘` (or `Ctrl` off Apple platforms) displays matching shortcut hint badges.
macOS forwards unhandled `Escape` presses from the native shell to Web so
dialogs and stop-run respond consistently. Keep the scope selector and search
field visible. Focus the field on open. Move the highlight with the arrow keys
or `Ctrl+N` and `Ctrl+P`. Scroll the highlighted row into view. Escape returns
focus to the opener. Click the Bot avatar or name to return to Main chat. Use
`⌘[` and `⌘]` to cycle through Sessions in the current Bot.

Keep the same controls and row layout in both scopes. Pin the selected Bot's
Main chat, or use the route Bot in All bots. New starts a Session with that
Bot. List other matching Bots after Sessions. Keep Workspace links in both
scopes and pin All sessions at the bottom.

Show Main chat, active trees, and recent history. Give active rows a live
status dot and a status label. Keep titles wide enough for CJK text.
Center each row of Bots. Show the name below the avatar and place All first.
Limit the selector to two visible rows. Scroll the selected Bot into view.
Keep Task keys searchable alongside chat titles. Highlight the
first result on open. Expand active trees and the current Session tree.
Collapse other trees with a clear branch count control. Indent child rows
along one left rail. Show a Task key on root rows and flat search results.
Search across all categories. Show relative times and live status signals.
Allow single and bulk mark-read actions without navigation. Fade the bottom of
the scroll area when more rows are below it. Keep `All sessions · N` visible
with the deduplicated total for the scope.

**Model Picker.** Keep the Model Picker open after selecting a reasoning model
that exposes thinking levels so the Owner can adjust thinking effort in place
before closing with Escape or an outside click. Present Thinking Level as a
discrete horizontal track-and-knob slider (`role="slider"` with horizontal
rail, left active fill, stop ticks, circular drag knob, and stop labels below
the track) matched to the target model's supported levels, supporting click,
horizontal pointer drag with pointer capture, keyboard arrow/Home/End keys,
composited fill and knob motion, and `prefers-reduced-motion`.

**Chat.** Reading prose uses `--dex-prose` (`15px` on Pointer at `1.62`
line height with `-0.011em` Latin tracking, `17px` on Touch; `1.75` for a
CJK-dominant message — Dex selects per message by character share, so mixed
or very short messages may keep the Latin rhythm); blocks sit 14px apart,
lists keep a 6px item rhythm, and Markdown headings step down an editorial
ladder (`24 / 20 / 18 / 15px`). In centered mode, prose text blocks (`p`,
`ul`, `ol`, `blockquote`) cap at `64ch`; in wide mode, prose uses the full
`1280px` container width (`100%`) with wider line height (`1.68` / `1.8`
CJK) so the Wide toggle genuinely lets users see more per screen without
losing scan-back legibility.
Inline code scales to `0.85em` relative to its parent text so it matches
body and heading x-height. Streaming paragraphs temporarily disable
`text-wrap: pretty` to avoid reflow jitter. Workspace chrome (`Sidebar`,
`SessionRail`), tool steps (`ProcessCard` / `Trace`), times, and usage stay
in the Detail tier (`13px` on Pointer, `15px` on Touch) and quiet labels
(`12px` caption / `11px` micro), giving a full 2px font-size and ~6px
line-height separation below `15px` prose. The message column and composer
share one container boundary at the 760 and 1280 reading widths: 16px side
padding on narrow panes, 24px on wide ones. Rows inside a turn sit 8px
apart; turns sit 24px apart. User messages align right, replies left; time,
tools, and progress stay in the auxiliary tier with the single-line running
step, visible failure, and expand control. The composer uses the shared card radius (`rounded-dex-group`: 12px pointer / 16px touch) with `rounded-dex-field` inner controls. The
chat header carries session identity without a second content title, and a
side panel only recomputes available width.

**Board and Settings.** Standard and wide content containers cap at 816 and
1120, measured on the available content area excluding side navigation,
with 24px horizontal padding (16px narrow). Leave 24px from the title to
the first block and 12px from a group title to its cards. Dex uses a 4-tier
concentric radius scale from `apps/web/theme/tokens.json`: `radius-row` (6px
pointer / 10px touch) for rows, chips, `kbd`, and inner controls;
`radius-field` (8px / 12px) for standalone interactive controls (`Button`,
`Input`, `Textarea`, `Select`, `SegmentedControl` track, `QuickAddTask`,
Sidebar `Search`); `radius-group` (12px / 16px) for cards and overlays
(`InsetCard`, `Panel`, `Dialog`, `Popover`, `DropdownMenu`, `Command`); and
`radius-pill` (999px) for avatars, status dots, badges, and switches. Standard
toolbar controls share `h-9` (36px) height (`h-8` compact, `44px` on touch).
Cards use 16px inner list padding and one
shared hairline between adjacent rows; titles, card edges, and page
toolbars share the content boundary. Board task titles are the row's
primary text (number, owner, time secondary), desktop rows at least 44px
with columns aligned across groups. Show the Board title once, in the
phone header or the wider content heading. On phone Web and installed Web
apps below 640px, pair the Project and Bot filters. Put search and New task
on the next row. Use a two-column grid of status buttons with counts and
visible breakdowns. Keep each target at least 44px tall. Use 4px gaps
between these blocks so the first tasks stay in view.

Needs you is the page's one
high-attention group — a section dot plus the per-row reason tag carry it,
with no left bar, so its card edge aligns with every other group's, and
narrow screens wrap secondary fields first.
Show one page title. On phones, put it in the header. On desktop, put
primary actions beside the content heading. Remove empty header rows.
Use the heading to name the object. Put its state and primary action next
to it. Group controls by alignment and spacing. Omit taglines, repeated
labels, decorative empty cards and instructions that repeat a button.
If an action is unclear, rename it or move it next to its target. Keep
constraints, access scope, destructive effects and recovery steps visible.
Preserve accessible names and keyboard access. Do not move required text
to hover tips or disclosures.

Settings labels share one start edge, controls share a right edge, desktop
rows are at least 52px, and the hint sits 4px under its label; cramped
widths move the control below and keep the same target size.

### Core rules (Do / Don't)

- **Do** separate hierarchy with the canvas / surface / elevated roles above,
  mapped to shipped semantic tokens. Do not create literal `canvas` or
  `surface` token aliases in `apps/web`.
- **Do** keep one primary action per screen. Reserve the accent variant for
  the primary action or human approval. Use warm neutral steps or status
  tints for other elements.
- **Do** use the shared `Button` primitive for actions. Use `StatusBadge` for
  exceptions that need attention. Status badges include a text label and a shape marker,
  so status remains readable without color.
- **Do** map task and session states to the shared status vocabulary. Keep
  business components responsible for labels and actions, while primitives own
  tone, spacing, focus, and contrast.
- **Do** unify inline transcript surfaces into three tiers so conversation
  prose stays foreground:
  1. **Tier 1 — Editorial Rail**: Borderless single-line disclosures and 2px
     semantic left-rail rows (`.dex-rail`) for Process (reasoning & tools),
     live Task status, child Sessions, silent traces, file/collapsed Artifact
     versions, operational notices, errors, retries, and compaction notes.
     Task and child Session rows share the same live beacon + status text +
     compact `Open session` / `View session` link grammar; never display an
     outlined `Status unavailable` badge — show `Connecting…` / `Reconnecting…`
     during stream handshakes or outages, recover live running/idle state from
     session metadata when available, and fall back to quiet `Offline` text.
  2. **Tier 2 — Unified Content Frame**: Embedded rich media and code blocks
     (expanded HTML Artifact previews, Code blocks, Mermaid diagrams, and
     GenUI `spec` blocks) share one quiet tinted hairline frame
     (`.dex-content-frame`, `rounded-lg`, transparent single-surface 28px/32px
     utility bar separated by a soft hairline). HTML Artifact previews stay
     expanded by default and collapse smoothly back onto the Tier 1 Editorial
     Rail.
  3. **Tier 3 — Focal Attention**: Reserve elevated single-layer `InsetCard`
     framing for human input gates (`QuestionCard` / approvals) and reserve
     soft warm tint + primary action emphasis for `in_review` / `blocked` Tasks.
- **Do** preserve all Process Card semantics on the Tier 1 Editorial Rail: one
  Process block per running turn in all sessions including Main; “Thinking next
  step…” between tool calls; a left-ruled thought whisper with eased fade when
  closed during thinking or between tools; a failure count chip for unresolved
  failures; one compact summary when finished; short failure title and exit code
  for a stopped turn without a reply; neutral retry count after a successful
  retry; ordered steps and intermediate messages with consecutive read-only
  steps grouped; keeping the same block and open state when the final reply
  starts; smooth interruptible `grid-template-rows` collapse over
  `--dex-duration-220` (`--ease-out-strong`), with `0s` transitions under
  `prefers-reduced-motion`; direct single-step display on finished single-step
  turns; and keeping human approval, child, Task, and Artifact Version surfaces
  outside the Process block in both states.
- **Do** use single-layer `InsetCard` / `Panel` surfaces on top of the canvas
  rather than nested double-bordered trays. Use the approved semantic gradients
  and the named scale. Avoid arbitrary pixel sizes (`text-[13px]`) or palette
  colors (`bg-blue-500`).
- **Don't** lock iOS or Android tablets to a phone layout. Pick Mobile, Pad, or
  Desktop tiers from the available window size and keep touch-first ergonomics
  on touch devices.

## 3. Platform decision rules and machine-checkable contracts

The former "80/20" split is retired. It named owners but never decided a
conflict. The rules below decide by scenario. Color is never decided per
platform: every surface consumes the same generated Radix semantic tokens
(§4), so Spectrum, HIG, and Material supplies patterns and interaction
behavior, never a second palette.

| Scenario                                                          | Governing source                                                     | Dex rule                                                                                                                                                                                                                          |
| :---------------------------------------------------------------- | :------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Shared Web content (browser pages and the `DexShell/2` workspace) | Adobe Spectrum semantics (component states, focus behavior, density) | shadcn/Base UI primitives on generated tokens; Newsreader display, Geist UI, and Geist Mono; exactly two densities, `Pointer` and `Touch`. Web CSS and business components never branch on iOS vs Android.                        |
| macOS native shell (title bar, menus, vibrancy, window)           | Apple HIG                                                            | NSGo and AppKit own window controls, drag areas, menus, and window material. Web owns workspace titles and controls.                                                                                                              |
| iOS and iPadOS system UI (sheets, safe areas, Dynamic Type)       | Apple HIG                                                            | HIG interaction and accessibility requirements win over Web patterns; touch tier sizes come from tokens (44pt targets, 52pt rows).                                                                                                |
| Android native shell (Back, dialogs, widgets, TalkBack)           | Material Design 3                                                    | Android owns system Back and hands it to Web when the bridge reports that Web can handle it.                                                                                                                                      |
| Native WebView boundary                                           | Dex contracts (§6, native-client.md)                                 | One WebView per workspace. Web owns routes. NSGo owns phone Bots and tabs when negotiated. Native sends appearance, safe-area, keyboard, and Back signals.                                                                        |
| Conflict between sources                                          | Priority order                                                       | Platform interaction and accessibility requirements (HIG/Material/WCAG) beat upstream visual patterns, which beat Dex preferences. A Dex preference that overrides a platform requirement must be recorded below with its reason. |

`DexShell/2` is the only supported native workspace protocol.

**Dex exceptions (recorded, with reasons).**

- **E1 — One Radix palette for all hosts.** Spectrum/Material provide no
  colors here. Reason: a single `tokens.json` source feeds Web CSS and both
  native shells through one generator, so state and selection cannot drift
  per platform.
- **E2 — Web font roles and native shell faces.** The Web canvas uses the
  display, UI, and code stacks in §5 on all hosts. The native shell uses
  system faces to match the OS.
- **E3 — Exactly Pointer/Touch density on Web.** No compact/comfortable
  Spectrum densities and no per-OS branches. Reason: density is selected by
  host/input, while window size tiers (Mobile/Pad/Desktop) are a separate
  axis (§5, §6).
- **E4 — One accent action per screen.** Stricter than Spectrum/Material.
  Reason: the Bot-First model has one focal surface ("Needs you"); a second
  solid primary competes with human approvals.
- **E5 — Generated motion tokens.** Durations live in `tokens.json`
  (`meta.motion`) and are emitted as `--dex-duration-*` variables; entrances
  are limited to the named classes in `styles.css`. Reason: motion stays
  reviewable and lint-enforced instead of scattered per component.
- **E6 — The design preview is development-only.** `/design-preview` exists
  only in the dev bundle and answers not-found in production. Reason: it is
  a review instrument composed of product primitives, not a shipped surface.
- **E7 — Component sizes keep Dex measures, not spacing tokens.** Touch
  targets (44px), row minimums (52px), the 816/1120 content measures and the
  760/1280 chat column are documented Dex geometry (§2), enforced as a 4px
  size grid. Reason: Spectrum's layout tokens govern spacing between
  elements, not component dimensions or reading measures; claiming the 4px
  size grid _is_ Spectrum would be false, so the lint message names it Dex.
- **E8 — No Button minimum width.** Spectrum asks for 2.25x the button
  height; Dex keeps label-sized buttons in dense toolbars and dialogs.
  Reason: Pointer density in the sidebar, Board, and composer would grow
  visibly for one-word actions; padding still follows the half-height rule.
- **E9 — Two Dex component spacing steps (10px, 14px).** Tailwind numeric
  spacing may use the 2.5/3.5 half-steps inside components; literal px/rem
  spacing may not. Reason: Spectrum component spacing is calculated per
  component and is explicitly not the layout token list, while literal
  values in CSS are layout decisions and must name a token.

- **E10 — Shared slot skins and optical Switch size.** Put all stock
  primitive skins in `apps/web/src/styles.css`. The round thumb and its
  track use an optical fit. Lint permits only `width: 38px` and
  `height: 22px` on `[data-slot="switch"][data-size="default"]` in that
  file. Keep the touch target at least 44 × 44px.

- **E11 — Pointer `prose: 15px`, `detail: 13px`, and `micro: 11px` scale steps.**
  Dense agent workspaces (Craft Agents, Linear) separate reading prose from
  controls and tool traces with a full `2px` font-size and `~6px` line-height
  step. `tokens.json` emits `--dex-prose: 15px` (`17px` on Touch),
  `--dex-detail: 13px` (`15px` on Touch) for `Sidebar`, `SessionRail`,
  `ProcessCard`, and `Trace`, and `--dex-micro: 11px` on both tiers for
  uppercase micro headers, keycaps, badges, and compact footnotes. Reason:
  Spectrum's Major Second scale omits `13px` and `15px`, so this recorded
  exception establishes unmistakable foreground/chrome separation.

### Five-domain audit

Each domain lists the upstream source, the current state on `main`, the rule
Dex adopts, recorded exceptions, and the check that verifies it. _"Lint"_
means `.mise/scripts/check-design-lint.ts` (web and `--native` modes, wired
into `check-web` and `check-native-colors`, with `--self-test` fixtures);
_"color checks"_ means `check-css-colors.ts` plus `check-native-colors`;
_"contracts"_ means `apps/web/tests/design-contract.e2e.ts`, which runs in
CI for UI changes (check-fast `design-contract` job).

**Typography and density.** Sources: [Spectrum typography](https://spectrum.adobe.com/foundations/typography/overview),
[Apple HIG typography](https://developer.apple.com/design/human-interface-guidelines/typography),
[Material 3 typography](https://m3.material.io/styles/typography/overview), [Radix Colors](https://www.radix-ui.com/colors).
Current: generated Pointer/Touch type tiers in `tokens.json meta.sizes`;
display, UI, and mono stacks in `styles.css`; native shell consumes `shellSizes(cx)`.
Adopted: Web uses the Tailwind text scale or `text-dex-*` generated sizes;
weights are the named scale or `font-dex-display` (560); `tabular-nums` for
counts/timestamps; inputs ≥16px on touch (§5). Native `FontSize` values come
from the generated sizes. Exceptions: E2/E3. Verification: lint bans
arbitrary `text-[…]`, `font-[…]`, `leading-[…]`, CSS font literals, and
native `FontSize:` literals outside the widget file; contracts verify the
display-tier title floor and touch targets.

**Layout and spacing.** Sources: [Spectrum layout spacing](https://spectrum.adobe.com/foundations/layout-and-structure/spacing/layout-spacing),
[Spectrum component spacing](https://spectrum.adobe.com/foundations/layout-and-structure/spacing/component-spacing),
[Spectrum containers](https://spectrum.adobe.com/foundations/layout-and-structure/containers),
[HIG layout](https://developer.apple.com/design/human-interface-guidelines/layout),
[Material 3 layout](https://m3.material.io/foundations/layout/layout-overview),
[Spectrum attention hierarchy](https://spectrum.adobe.com/foundations/composition/attention-hierarchy).
Current: Spectrum layout spacing tokens (1/2/4/6/8/12/16/20/24/32/40/48/56/
64/80/96) for literal spacing; Tailwind numeric spacing on the same tokens
plus Dex's two component steps (E9); content measures 816/1120, chat column
760/1280; radii and row minimums generated per density. Spectrum rejects
fixed linear grids, so no rule here claims every spacing is a multiple of
4. Use named or generated radii on components. Pages compose through
`FramedPage`/`MainPane` with the §2/§6 geometry for Chat, Sidebar, Board,
and Settings. Exceptions: viewport-relative sizes (`%`, `vw`, `dvh`) and
line-relative caps (`lh`) for content sizing, `env()` safe-area insets, and
hairlines (1px on Web, 0.5pt or 1pt on native) are deliberate non-grid
values. The streaming caret, spinner, and default Switch use fixed optical
sizes in `styles.css`. Lint checks their exact declarations. The same layout checks cover CSS, JSX style
strings and Tailwind classes throughout `src`, including `components/ui`.
Browser contracts check sidebar geometry and drawer rows.

**Components and states.** Sources: [Spectrum Button](https://spectrum.adobe.com/web/rsp/components/button),
[HIG buttons](https://developer.apple.com/design/human-interface-guidelines/buttons),
[Material buttons](https://m3.material.io/components/buttons).
Current: one `Button` prop contract and one `StatusBadge` vocabulary on
generated tokens (below). Adopted: business components compose the stock
`ui/` primitives; status is text plus a shape marker, never color alone;
current rows use a tomato tint and hover wells use a neutral step (§2).
Exceptions: E4 and E10.
native system widgets keep their platform text ramp (documented in the
native lint). Verification: TypeScript variant/tone types plus lint bans on
hand-set `data-emphasis`/`data-slot="button"`; contracts count visible
accent actions per core screen (≤1).

**Motion and interaction.** Sources: [Spectrum motion](https://spectrum.adobe.com/foundations/motion/overview),
[HIG motion](https://developer.apple.com/design/human-interface-guidelines/motion),
[Material motion](https://m3.material.io/styles/motion/overview).
Current: named entrance/spinner/step classes in `styles.css`, strong ease
curve defined once, durations generated from `meta.motion`. Adopted: motion
communicates state or spatial continuity only; components use named
`dex-anim-*`/`dex-rise-in` classes or stock `animate-*`. Tailwind duration
and delay utilities must use a value from `meta.motion.durations` or zero
to disable motion. CSS uses the generated variables. The reduced-motion
rule uses 0.01ms to preserve completion events (E5). Lint rejects arbitrary
motion utilities, raw nonzero CSS durations outside that rule and unknown
duration tokens. The browser contract emulates `prefers-reduced-motion`
and checks the resulting durations.

**Accessibility.** Sources: [HIG accessibility](https://developer.apple.com/design/human-interface-guidelines/accessibility),
[Material accessible design](https://m3.material.io/foundations/accessible-design/overview),
[WCAG](https://www.w3.org/WAI/standards-guidelines/wcag/).
Current: AA contrast floors in §4's token table; global `:focus-visible`
ring; reduced-motion global rule; touch targets and 16px inputs in §5.
Adopted: body/metadata text ≥4.5:1, large text and UI boundaries ≥3:1;
every state change remains visible under reduced motion; keyboard focus is
never removed without a `focus-visible` replacement in the same element
(programmatic-focus landmarks excluded — headings, `main`, `tabIndex={-1}`
targets, and overlay panels). Exceptions: none for contrast; the focus
exclusions above are recorded here. Verification: color checks keep the
token-only pipeline that makes contrast auditable; contracts tab to a
visible ring and emulate reduced motion; native VoiceOver/TalkBack and
real-device Dynamic Type remain device checks (see the verification matrix
in docs/dev/design-system.md) and are not claimed by browser tests.

**Spectrum 2 source classification (T-104).** Every design decision in the
Chat / Sidebar / Board / Settings pass is labelled by where it comes from.
`O` = the official Spectrum 2 text states it (linked). `D` = derived here
from a Spectrum principle applied to a Dex page. `E` = a recorded Dex
exception above. Nothing derived or exceptional may be cited as Spectrum.

| ID  | Decision                                                                                                                                                                                           | Class and source                                                                                                                                                | Landing point                                                                                                                                         | Verification                                                                                               |
| :-- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------- | :---------------------------------------------------------------------------------------------------------------------------------------------------- | :--------------------------------------------------------------------------------------------------------- |
| T1  | Font sizes only from the Major Second scale (10/11/12/14/16/18/20/22/25...); 13/15px are recorded in E11                                                                                           | O — [Typography system](https://spectrum.adobe.com/foundations/typography/typography-system#font-size): "Custom text ... should use a font size from this list" | Pointer chat prose uses `15px` (`--dex-prose`), chrome/detail uses `13px` (`--dex-detail`, E11), `micro` uses `11px`; headings take scale sizes       | Lint bans arbitrary font sizes; prose contract test                                                        |
| T2  | Reading prose uses editorial line height `1.62` (`1.75` CJK; `1.68` / `1.8` in wide mode)                                                                                                          | E11 — derived from Craft Agents / Linear (`15/24`) and Butterick measure                                                                                        | Markdown prose `text-dex-prose` (`1.62` / `-0.011em`); CJK adds `.dex-prose-cjk` (`1.75`); prose caps at `64ch` centered (`100%` wide)                | Browser contract measures English prose near `1.62` (`1.5–1.7`) and Chinese prose near `1.75` (`1.6–1.85`) |
| T3  | Title style (bold) for need-to-know text: file/task names, cards, panels; Detail is smaller, medium weight, muted                                                                                  | O — [Typography system](https://spectrum.adobe.com/foundations/typography/typography-system#type-styles-1)                                                      | Markdown h1/h2 bold; Board section titles 16px display; metadata/hints Detail-medium                                                                  | Design-contract title/colour checks; review                                                                |
| L1  | Layout spacing tokens are the geometric set 1...96; smaller = tighter, larger = more independent; fixed 8px-multiple grids are rejected                                                            | O — [Layout spacing](https://spectrum.adobe.com/foundations/layout-and-structure/spacing/layout-spacing) ("Why not a fixed grid?")                              | Paragraph/block rhythm 12px, list items 4px, sections 24px; lint token set                                                                            | `check-design-lint` spacing-literal + spacing utilities; self-test fixtures                                |
| C1  | Component-internal spacing uses per-component semantic values; density steps collections/containers by one token                                                                                   | O — [Component spacing](https://spectrum.adobe.com/foundations/layout-and-structure/spacing/component-spacing)                                                  | Pointer/Touch densities (E3); 10/14px inside components only (E9)                                                                                     | Lint distinguishes literals from utilities; self-test fixtures                                             |
| C2  | Containers separate by background step, border without fill, or spacing (least emphasis); emphasized/shadowed containers sparingly, generally one group per page; padding by size 8/12/16/24/32/40 | O — [Containers](https://spectrum.adobe.com/foundations/layout-and-structure/containers)                                                                        | Use `shadow-pane` on the desktop canvas. Use `shadow-inset-card` on single-layer `InsetCard` / `Panel` surfaces.                                      | Lint reserves `shadow-card` for approved floating surfaces. Check card and pane layers in the browser.     |
| A1  | High-attention elements sparingly; only one element or group high per page; shadow and high-contrast colour both spend attention                                                                   | O — [Attention hierarchy](https://spectrum.adobe.com/foundations/composition/attention-hierarchy)                                                               | Give Needs you a dot and reason tag. Use a tomato tint and a 3px marker for the current sidebar row. Use `shadow-composer` for the floating composer. | Check Board alignment, sidebar selection, and Chat focus in captures.                                      |
| B1  | Button states default/hover/down/keyboard-focus/disabled; focus = hover visual + ring; side padding = half the height; pending only for quick actions                                              | O — [Button](https://spectrum.adobe.com/web/rsp/components/button)                                                                                              | Use a tomato gradient, a `primary-highlight` top edge, and `shadow-primary` for primary and accent buttons. Add press feedback and a focus ring.      | Check the focus ring and at least 4.5:1 text contrast across the gradient in every state.                  |
| B2  | Text field states default/hover/focus/disabled/error; every field labelled; help text is not placeholder text                                                                                      | O — [Text field](https://spectrum.adobe.com/web/rsp/components/text-field)                                                                                      | `form` fields and model pickers: border ground, hover boundary, focus ring, error ring                                                                | Contract tabs to a visible ring; review                                                                    |
| B3  | Switch states incl. hover/down/focus/disabled/on; emphasized in settings forms; no indeterminate state                                                                                             | O — [Switch](https://spectrum.adobe.com/web/rsp/components/switch)                                                                                              | Style the 38 × 22px track and round thumb in the shared slot skin (E10). Use tomato on the checked track. Keep a 44 × 44px touch target.              | Check lint fixtures, track size, touch target, and Light and Dark states.                                  |
| B4  | Badges are non-interactive, text-labelled, and single per item; colour reinforces, never replaces, text                                                                                            | O — [Badge](https://spectrum.adobe.com/web/rsp/components/badge)                                                                                                | Board rows show at most one badge for an exceptional state.                                                                                           | Existing badge contracts; review                                                                           |
| D1  | Chat: body vs tool vs metadata voices, turn grouping, composer hierarchy                                                                                                                           | D — from T2/T3/L1/A1 applied to a transcript; Spectrum sets no chat page                                                                                        | Markdown rhythm, Detail metadata footers, composer focus                                                                                              | Before/after captures; prose contract                                                                      |
| D2  | Sidebar: current Bot/session is wayfinding (medium attention), hover one step below selected                                                                                                       | D — from A1/C2; no Spectrum sidebar page                                                                                                                        | `current` well + semibold; keyword focus rings on session rows                                                                                        | Sidebar geometry contract                                                                                  |
| D3  | Board: task title primary, key/owner/time secondary, columns share one title start                                                                                                                 | D — from T3/L1/A1; Dex Board layout is shipped (§6)                                                                                                             | Row lead alignment, blank lead on Needs-you rows                                                                                                      | Contract aligns card edges across groups                                                                   |
| D4  | Settings: headings and whitespace group rows; explanations sit under their heading, not beside it                                                                                                  | D — from L1/T3; help-text placement follows B2's principle                                                                                                      | `Section` caption on its own line; `SettingRow` hint as Detail                                                                                        | Screenshots; settings e2e                                                                                  |
| E7  | Component sizes (44px targets, 52px rows, 816/1120, 760/1280) stay Dex 4px measures                                                                                                                | E — recorded above                                                                                                                                              | Lint size grid, messages say Dex                                                                                                                      | Lint self-tests                                                                                            |
| E8  | No 2.25x button minimum width                                                                                                                                                                      | E — recorded above                                                                                                                                              | Dense toolbars keep label-sized buttons                                                                                                               | Review                                                                                                     |
| E9  | 10/14px component steps in Tailwind utilities only                                                                                                                                                 | E — recorded above                                                                                                                                              | Lint `TW_SPACING_PX`                                                                                                                                  | Lint fixtures (`p-2.5` pass, `mt-[10px]` fail)                                                             |
| E10 | Shared slot skins and default Switch optics                                                                                                                                                        | E — recorded above                                                                                                                                              | Exact selector in `styles.css` and 38 × 22px track                                                                                                    | Lint fixtures and browser contract                                                                         |

`Button` is the only action prop contract. Its legal `variant` to `data-emphasis` mapping is fixed:

| `variant`     | `data-emphasis` | Use                                           |
| :------------ | :-------------- | :-------------------------------------------- |
| `accent`      | `accent`        | The single primary CTA or human approval gate |
| `default`     | `primary`       | Regular high-contrast primary action          |
| `secondary`   | `secondary`     | Supporting action                             |
| `outline`     | `outline`       | Bounded secondary action                      |
| `ghost`       | `quiet`         | Low-emphasis action                           |
| `destructive` | `negative`      | Destructive action                            |
| `link`        | `link`          | Inline navigation                             |

Every Button must emit `data-slot="button"` and exactly one listed `data-emphasis`. The `accent` variant is reserved for the one primary action of a screen or modal context; `default` is the regular high-contrast action. Dialog and drawer confirms are the primary action of their modal context; the page behind them is inert.

**Hierarchy floors (bidirectional).** Use the gold scale to show layers on every screen. Keep at most one accent action and a display-tier page title (≥24px, weight ≥560) plus two distinguishable background layers on every core screen. Flat, single-step screens fail the design contract check (`apps/web/tests/design-contract.e2e.ts`), just as screens with competing accent actions do.

The needs-you state has one shared token set across Board and Bot avatars: amber tint ground (`orange-tint`), amber.9 solid dot or ring (`orange-solid`), and amber text (`orange`). Board's Needs you section and the session needs-you ring use these tokens; do not introduce a separate orange ramp.

`StatusBadge` must use the shared `Badge` primitive and one of the fixed tones `neutral`, `positive`, `notice`, `negative`, or `accent`. Badge text classes and status-dot classes are separate semantic slots. Positive, notice, and negative dots use `bg-green-solid`, `bg-orange-solid`, and `bg-red-solid` respectively. A status text token must never style a solid status dot.

## 4. Color and surface tokens

[`tokens.json`](apps/web/theme/tokens.json) is the single semantic
color source. Every value is an official Radix step reference (`gold.4`,
`crimson.11`, `blackA.5`, …; steps 1–12). `blackA`/`whiteA` ship one alpha scale
for both modes — the generator never invents Dark variants for them. Alpha
roles (`overlay`, `overlay-soft`) keep real transparency in Web CSS and emit
raw RGB + alpha to `apps/native`, so both clients consume the same source
values. `mise run generate theme` produces the
[Web CSS](apps/web/theme/tokens.gen.css) and the [native sRGB palette](apps/native/internal/theme/tokens_gen.go);
Web layout stays in `apps/web/src/styles.css`. Hand-written CSS, components,
and native views reference semantic tokens only — never hex/rgb/hsl literals,
named colors, CSS palette utilities (`bg-blue-500`), raw `black`/`white`
utilities, or fallback literals in `var()`. Opacity modifiers on a semantic
token (`bg-muted/60`, native `ui.Alpha(tokenColor, a)`) and `color-mix()` of
token references inherit the token color and stay allowed. Third-party brand
icon colors in `apps/web/src/lib/mcp-presets.json` are external identity data,
not Dex palette values.

| Design role                      | Web token                                 | Light step                               | Dark step                                            |
| -------------------------------- | ----------------------------------------- | ---------------------------------------- | ---------------------------------------------------- |
| Workspace ground                 | `sidebar`                                 | `gold.3`                                 | `goldDark.1`                                         |
| Tray                             | `background`                              | `gold.4`                                 | `goldDark.2`                                         |
| Main canvas and inset card       | `card`                                    | `gold.2`                                 | `goldDark.3`                                         |
| Floating overlay                 | `popover`                                 | `gold.1`                                 | `goldDark.4`                                         |
| Hairline                         | `border`                                  | `gold.6`                                 | `goldDark.6`                                         |
| Field boundary                   | `input`                                   | `gold.7`                                 | `goldDark.7`                                         |
| Main text                        | `foreground`                              | `gold.12`                                | `goldDark.12`                                        |
| Metadata text                    | `muted-foreground`                        | `gold.11`                                | `goldDark.11`                                        |
| Primary action                   | `primary`                                 | `tomato.11`                              | `tomatoDark.10`                                      |
| Primary action text              | `primary-foreground`                      | `gold.1`                                 | `goldDark.1`                                         |
| Primary top edge                 | `primary-highlight`                       | `whiteA.4`                               | `whiteA.4`                                           |
| Sidebar selection                | `sidebar-accent`                          | `tomato.3`                               | `tomatoDark.3`                                       |
| Sidebar selection text           | `sidebar-accent-foreground`               | `tomato.12`                              | `tomatoDark.12`                                      |
| Attention (text / tint / marker) | `orange` / `orange-tint` / `orange-solid` | `amber.12` / `amber.3` / `amber.9`       | `amberDark.11` / `amberDark.3` / `amberDark.9`       |
| Success (text / tint / marker)   | `green` / `green-tint` / `green-solid`    | `jade.12` / `jade.3` / `jade.9`          | `jadeDark.11` / `jadeDark.3` / `jadeDark.9`          |
| Error (text / tint / marker)     | `red` / `red-tint` / `red-solid`          | `crimson.11` / `crimson.3` / `crimson.9` | `crimsonDark.11` / `crimsonDark.3` / `crimsonDark.9` |
| Destructive action               | `destructive`                             | `crimson.11`                             | `crimsonDark.10`                                     |
| Destructive action text          | `destructive-foreground`                  | `gold.1`                                 | `goldDark.1`                                         |
| Unread marker                    | `blue-solid`                              | `blue.9`                                 | `blueDark.9`                                         |
| Scrim                            | `overlay`                                 | `blackA.5`                               | `blackA.5`                                           |
| Soft scrim                       | `overlay-soft`                            | `blackA.1`                               | `whiteA.1`                                           |
| Strong scrim                     | `overlay-strong`                          | `blackA.6`                               | `blackA.6`                                           |
| Vibrancy chrome                  | `vibrant-*`                               | `blackA.1`–`blackA.8`                    | `whiteA.2`–`whiteA.9`                                |
| QR code ground                   | `paper`                                   | `gold.1`                                 | `whiteA.12`                                          |

On touch hosts, use `sidebar` behind grouped `card` rows. Separate rows with
foreground ink at 12% opacity through `--dex-separator-alpha`.

Use `color-mix()` with semantic tokens for the vertical primary gradient.
Use `primary-highlight` for its 1px top edge. Keep primary action text at
4.5:1 or higher across the gradient in Light and Dark. Check each state,
including rest, hover, press, keyboard focus, and disabled. Use at least
4.5:1 for body and metadata text and at least 3:1 for large text and UI
boundaries.

### Semantic shadows and scrims

The theme generator takes shadow colors from Radix alpha steps in
`tokens.json`. It defines the shadow geometry and emits the CSS variables.
`styles.css` maps the generated variables to Tailwind utilities.

| Utility             | Generated variable        | Use                                                                |
| ------------------- | ------------------------- | ------------------------------------------------------------------ |
| `shadow-pane`       | `--dex-shadow-pane`       | Inset main canvas on desktop browsers and macOS desktop hosts      |
| `shadow-inset-card` | `--dex-shadow-inset-card` | Single-layer `InsetCard` / `Panel` surface                         |
| `shadow-composer`   | `--dex-shadow-composer`   | Floating Chat composer                                             |
| `shadow-primary`    | `--dex-shadow-primary`    | Primary and accent button skin                                     |
| `shadow-card`       | `--dex-shadow-card`       | Provider model listbox, jump-to-latest button, and activity island |

Use the `overlay` roles for scrims and the generated `vibrant-*` roles for
macOS vibrancy chrome.

### Enforcement

`mise run check web` (including the PostCSS-based
`.mise/scripts/check-css-colors.ts`, which parses every tracked
stylesheet under `apps/web/src` and rejects literal colors in declaration
values) and `.mise/scripts/check-native-colors` (wired into
`check native`, the fast local gate, and the PR `check-fast` workflow) fail
on wrong color **sources**, not on effects: raw `black`/`white` or palette
utilities (including `components/ui/`), hex/rgb/hsl/oklch literals, named
colors, literal `var()` fallbacks, literal-composed `color-mix()`, arbitrary
shadow/backdrop values carrying literal colors, hand-written shadow stacks in CSS
that do not resolve to the generator's dex shadow vars (the unaliased
`shadow-inner` tier is banned until it gets a dex stack), and native literal
sRGB values / `core.RGB(0x…)` / `ui.Black` / `ui.White`. A token-based
`shadow-card`, `backdrop-blur-sm`, or native shadow style passes. Generator
drift is checked by `mise run generate --check theme`. Test fixtures and
generated output are exempt; `shadow-none` only resets stock component
defaults; entrance `filter: blur()` is motion, not a backdrop. The native
`overlaySoft` palette entry currently has no consumer — it is generated for
Web/native parity. See the scripts for the exact patterns.

## 5. Typography and density

- Use `font-display` (`font-optical-sizing: auto`) with `font-dex-display`
  (560), `leading-dex-display` (1.08), and `tracking-[-0.03em]` for `30px`
  page titles and `24px` embedded Task Detail titles (`36px` at `-0.035em`
  reserved for the Chat welcome hero); use `font-dex-display` on `Section`
  (`20px`), Board group titles (`18px`), and Markdown h1–h3
  (`24 / 20 / 18px`). The `--font-display` stack starts with
  `Newsreader Variable` (`opsz.css`) and `Newsreader Fallback`, then uses
  New York, Iowan Old Style, Georgia, Songti SC, STSong, Noto Serif CJK SC,
  and the system serif fallback.
- Use `--font-sans` for forms, buttons, sidebar rows, body/prose text, and
  Trace. The stack starts with `Geist Variable` and `Geist Fallback`, then
  uses system CJK sans faces. Reading prose uses `15px / 1.62` (`-0.011em`
  Latin, `1.75` CJK; `1.68 / 1.8` in wide mode) and keeps `h4` in sans
  `15px` semibold with tight bottom spacing (`mt-5 mb-1`). Sidebar and
  `SessionRail` section headings (`Bots`, `Active`, `Recent`) use quiet
  `12px` medium sentence case.
- Use `Geist Mono Variable` with `font-feature-settings: "zero" 1` for
  commands, code, logs, IDs, and shortcuts. Scale inline Markdown code to
  `0.85em` relative to its parent text. Use `tabular-nums` for counts,
  durations, and timestamps. The native shell uses its system font for its
  own chrome.
- **Scale and density**: Density and window size are separate axes. Density
  (`Pointer` or `Touch`) is selected by host and input — browsers and the
  macOS embedded canvas are Pointer at every width; iOS, iPadOS, and Android
  embedded canvases are Touch at every width — while Phone/Desktop
  size tiers (§6) follow the available window width only (`< 640px` vs
  `>= 640px`). Web CSS never branches on the operating system.
  - Keep Desktop structured. Pointer hosts use `15px` reading prose, `14px`
    form/body controls, `13px` detail (`Sidebar`, `SessionRail`,
    `ProcessCard` / `Trace`, E11), `12px` caption, and `11px` micro.
  - Touch hosts use the generated touch tier: a 34/700 title on tab roots,
    17/600 row names, 17 body & prose, 15 detail, 13 uppercase section labels
    (`tracking-wider`), 12 captions, and 11 micro. Use points in native
    views and CSS pixels under `.dex-mobile`.
    Keep inputs at 16 or larger and primary targets at least 44 × 44. Use a
    52 minimum row height, 40 avatars and search fields, 12 field and avatar
    radii, and 20 group radii.
  - Web owns tab titles, navigation, and section headings.

## 6. Cross-platform shell parity

The [native client contract](docs/dev/native-client.md#native-first-boundaries)
sets the order of the shell and workspace changes.

- **Unified responsive shell:** Web and native use two width tiers based on
  window width only (never height or a separate tablet tier):
  - **Phone** (below `640px` / `40rem`): Only iOS and Android phones with DexPhoneChats/1 open native Bots at `/bots`. Show Bots, Projects, and Board in that order. Place Settings at the top left and the current create action at the top right. Keep macOS and tablet navigation unchanged at every width. Keep Chat and all details in the same WebView. Hide tabs for details, overlays, and the keyboard. Keep the list search and scroll position on Back. Web uses the shared sidebar drawer below 1024px.
    On older native phone hosts the `/bots` home screen acts as a full-screen mirror of the
    desktop sidebar: top-left global **Settings** (with provider-error dot),
    screen-centered **Dex** title, and top-right global **Search**; below it,
    the four shared Workspace shortcuts (**Board** with attention badge,
    **Artifacts**, **Automations** with failure dot, **Integrations**) in one
    equal-width row (wrapping to `2×2` on narrow screens or large text); below
    that, a **Bots** section with `+` (`New bot`) and a compact centered
    single-column list (40px avatar left-aligned beside the Bot name, real
    status/unread indicators on the right only when active, no heavy cards,
    chevrons, or per-row gears, max-width capped on wider phones so short names
    stay balanced). Direct destinations return to `/bots`, while deeper routes
    keep step-by-step Back.
  - **Desktop (including tablets)** (`640px` and above): Touch and mouse share
    the same desktop layout at the same width, with one two-state left sidebar
    (full open or completely hidden at `0px`; no `52px` icon rail). On Web and macOS,
    `>= 1024px` docks the resizable sidebar (`180–380px`, default `260px`) and
    `640–1023px` opens the exact same sidebar content in a left overlay drawer
    via the header `Show sidebar` button or `⌘B`. On native (`DexNativeNav/1`),
    older Mac hosts, iPadOS, and Android tablets share the native sidebar (`260pt`
    default, clamped on narrow windows, `0pt` when collapsed) and reopen it
    from Web's `Show sidebar` header button or `⌘B`. On macOS, NSGo owns window
    controls, menus, and window material.
- **Mobile / iPhone:** Show `< Bots` back on native phone Chat. Web shows `Show sidebar`. The
  three-part Chat header keeps the navigation/back control on the left, a
  single-line non-interactive title in the middle (`Bot avatar + Bot name` on
  Main chat, or `Bot avatar + current Session title` on non-Main sessions, with
  no stacked Bot subtitle, `Child session` label, status badge, or secondary
  Task context bar / Timeline link), and a single `More (…)` trigger on the
  right.
  The minimal `More` menu on phones keeps only `Board` (opening the shared
  `SessionRail` in a bottom sheet, which provides `+` New task/session and
  `Back to Main`), `Settings` (accessible name `Bot settings`, unsaved-draft
  dot, and `Automations` inside Bot settings), `Artifacts`, and `Desktop` / `Hide desktop`
  (accessible name `Remote desktop` / `Hide remote desktop`) only when the
  effective Runner is online/available (including `local`) or already open to
  hide. Phone `/bots` rows stay free of per-row settings gear buttons (desktop
  `/bots` keeps its settings gear). Desktop keeps its original
  `PanelRight` / `Board` header toggle with no `More` menu. On older native phone hosts, the
  `/bots` home screen omits any bottom tab bar: global `Settings` (with
  provider-error dot) sits top-left, `Dex` is centered across the screen, and
  global `Search` (matching Bot names, models, providers, and workspace pages)
  sits top-right. Below the header sit the four shared Workspace entries
  (`Board`, `Artifacts`, `Automations`, `Integrations`) in one equal-width row
  (wrapping `2×2` on narrow screens or large text) and the `Bots` section with
  `+` (`New bot`) and a centered single-column Bot list (40px avatar beside
  left-aligned name, trailing status only when active/unread, no permanent
  inline filter box or per-row gears). On phones, show CLI
  usage in Providers. Keep the Settings index and Bots list free of separate
  Quota rows.
  Mobile headers use 56px
  (`h-14`). Narrow Web headers use a 44px sidebar control.
- **Desktop / macOS / Tablets (`>= 640px`):** The left sidebar has only two
  states: full open or completely hidden (`0px`, no `52px` icon rail). In
  windowed macOS, NSGo configures a 52 pt hidden title bar (traffic lights
  centered at 26 pt). When the sidebar is open, the shell uses a 6 px outer
  inset and 40 px header bars so the traffic lights, the expanded sidebar
  toggle, and the main pane header share one 26 pt horizontal centerline. When
  the sidebar is hidden in windowed macOS, the main pane goes full-bleed (no
  outer inset or corner radius behind the traffic lights), keeps a 52 pt title
  bar centered at 26 pt, and keeps the `Show sidebar` button at the same
  leading coordinate used in the expanded state. Fullscreen clears host title
  bar geometry and restores the standard desktop inset. Wide Chat (`>= 1024px`
  with `>= 840px` stage) docks the right Session rail for both touch and mouse;
  narrower windows open Board as a right slide-over drawer from the Chat header
  `Board` button. On macOS, `⌘J` opens the Session Switcher dialog through the
  View menu.
- **Android phones and tablets:** Use the shared touch layout. Android owns
  system Back. The WebView reports whether it can close an overlay or open
  a parent route.
- **Workspace startup:** On iOS and Android, restore the last route.
  On first launch, open Bots below 40 rem and Main Chat at larger widths.
  Keep one `DexShell/2` WebView mounted across navigation and size changes.
  On macOS, Web uses host geometry to clear the window controls.

### Screen layout parity

- **Bot identity.** Web and native use the same avatar for each Bot: the
  mascot or uploaded image the Bot chose in its settings, else the mascot its
  ID hashes to, with the Dex teapot for the default Bot. Show the avatar beside
  Bot names in the sidebar, Bots list, Chat header, Board rows, and Task Detail.
- **Bots.** On Web at all widths, keep an inline client-side `Search bots` filter over
  `name`, `modelId`, and `provider` above the single-column list with status
  and per-row settings gear. On older native phone hosts, `/bots` is the full-screen home screen
  with top-left global `Settings`, centered `Dex` title, top-right `Search`,
  four shared Workspace entries (`Board`, `Artifacts`, `Automations`,
  `Integrations`), and a `Bots` section (`+` `New bot`) using a centered
  compact single-column list (40px avatar left-aligned beside the Bot name,
  real running/attention/unread indicators on the right only when present,
  capped max-width on wide phones, with no cards, chevrons, per-row gears, or
  permanent filter box). Animate the avatar during
  active work. Respect reduced motion preferences. Keep all controls at least
  44×44px.
- **Sidebar and drawer.** Use a warm paper search field with a shortcut hint.
  Give current rows a tomato tint and stronger text. Use `ScrollFade` at scroll edges. Hide its fade when a row
  has visible keyboard focus. Put Search at the top of the sidebar above the
  Workspace roots: Board and Integrations (`/integrations`). Keep Create Bot in
  the Bots section title. Keep Bot row positions fixed and minimal: show only
  `[BotAvatar] [name] [status]` (no inline `+` or `⚙` buttons; native desktop
  keeps a right-click context menu). The aggregate status reflects that Bot's
  Main session plus Draft/attention indicators: `needs` when Main waits for the
  Owner, asks a question, or is stalled, and `working` while Main runs or queues
  input; child sessions, Tasks, and Automations never light the dot. Do not put
  any Sessions list in the left sidebar or drawer on Web or native: sessions
  are reached through the wide desktop Session rail, the Session Switcher,
  and the `All sessions` fallback.
  Desktop geometry for Board, Artifacts, Integrations, Bot, Quota, and Settings
  rows is 8px container inset, 8px row padding, a 28px first column, and a 10px
  column gap (36px row height for nav/footer rows and 40px for Bot rows), so
  titles start 54px from the sidebar edge (the tablet drawer grows rows to at
  least 44px). Native touch platforms use the theme touch sizes instead: a 40pt
  first column, a 12pt gap, and 52pt rows. Anchor Quota, Settings, and
  workspace switching in the footer using lightweight borderless navigation
  rows (`rounded-lg`). On a docked touch sidebar, that footer is an independent
  status area below a rule: Quota first, then workspace/settings controls.
- **Session navigation.** Use the right Session rail on wide desktop Web.
  Keep the same Session Switcher dialog on narrow desktop, tablet, phone, and
  native clients. Adapt its width and height to the viewport.
- **Chat.** Show a teapot badge with a warm halo, a serif welcome heading,
  and a 2 × 2 grid of cards with live data or shortcuts in the empty state.
  Use warm oat user bubbles and warm paper code blocks with a header.
  Use `ScrollFade` at the transcript edge. Use a floating composer with
  `rounded-3xl` and `shadow-composer`. Render `QuestionCard` as a single-layer
  `InsetCard` with a tinted attention header and mono answer keycaps. After a
  successful save, show
  Answer saved before the card closes. Keep the receipt fully visible at
  390 × 450px. Use one unified Session Header. On Chat routes, the desktop header
  shows a direct `[BotAvatar + Bot name]` link to Main chat beside `/`, the linked
  `T-xxx` Task key and status when present, and the static Session title. On
  phones, the single-line header shows only `[BotAvatar + Bot name]` on Main
  chat or `[BotAvatar + current Session title]` on non-Main sessions, with no
  subtitles, status badges, or Task context bar below. Desktop keeps its
  `PanelRight` / `Board` toggle (beside `Remote desktop` when available) with
  no `More` menu. On phones, the trailing edge keeps a single `More (…)` menu
  button whose minimal menu holds only `Board` (opening the shared
  `SessionRail` bottom sheet for `+` New task/session and `Back to Main`),
  `Settings` (accessible name `Bot settings`, with unsaved-draft dot and
  `Automations` inside), `Artifacts`, and
  `Desktop` / `Hide desktop` (accessible name `Remote desktop` /
  `Hide remote desktop`) only when the effective Runner is online/available
  (including `local`) or already open. Phone `/bots` rows omit per-row settings
  gears (desktop `/bots` keeps them). On Bot sub-pages, show a breadcrumb and
  omit chat-only actions.
  Use one composer card for all Sessions, including Main, Automations, and child Sessions.
  Keep the area above the card empty when idle. Use it for alerts,
  notices, the Dynamic Activity Island (aggregating this
  Session's active or unconfirmed monitors and direct active sub-sessions,
  hidden when there are no active or unconfirmed monitors, active sub-sessions,
  or errors), and exclusive focus cards for bot
  questions with a toggle to reveal the composer and a Stop
  action when stoppable. Inside the card, let the input grow with the draft.
  Keep Session settings collapsed behind the sliders button on narrow panes
  (`@max-lg/composer`) and visible inline on wide desktop composer cards
  (`@lg/composer`). On wide desktop cards, place the full-width multiline
  textarea above a toolbar row with attachments (`+`), inline model/location/
  context controls, and the tomato Send action. On narrow panes, keep
  attachments (`+`), input, sliders toggle, and primary action on one compact
  row with 44×44 touch targets; when expanded, move the input onto its own
  full-width row above the controls.
  Location opens an `AdaptiveOverlay` for Runner selection and working directory browsing.
  Show the Context ring only when usage is available. The ring opens usage
  details. A single line without attachments takes about 54px with settings
  closed. Use disabled muted or primary send when idle,
  and the same primary fill for the stop action and the split button for
  `Steer` / `Queue` and `Stop` when running.
  Center the island in the reading column. Limit it to 490px when collapsed
  and 760px when expanded. Show the priority item first. For concurrent work,
  show up to two Bot avatars with a child count and a terminal or clock with
  a monitor count. Include unconfirmed monitors in that count only. Use a
  bottom sheet on Mobile and expand in place on Pad and Desktop.
  Show active sub-sessions and active or
  unconfirmed reminders, checks, and processes in Monitors, omit ended
  monitors, and keep Outbox out of this island. Use tiered collapsed cues
  (red error, warm orange for needs-attention sub-sessions or unknown state,
  primary-ink pulse with live `tabular-nums` elapsed time for running processes
  and sub-sessions, and quiet clock with countdown for scheduled waits; hide
  the island once all work ends) while showing explicit process labels and
  on-demand live masked output tails in expanded command details. Keep approvals,
  blocking errors, and their corrective actions visible. Make each primary
  touch target at least 44px wide and 44px high. Center Jump to latest on the
  transcript reading column above the composer. Use the same Web transcript and
  composer in the browser and the canvas. The composer uses a `rounded-3xl`
  two-tier floating card on desktop (`@lg/composer`) and a compact `rounded-2xl` bar with
  44×44 controls on narrow panes. Trace uses a muted pill collapsible trigger
  (`bg-muted/70`, `rounded-xl`) and a bordered live running step card
  (`rounded-xl border bg-card`).
- **Artifacts.** Put the shared `/artifacts` link between Board and Integrations
  in Workspace navigation. Use a collapsible list beside the preview on desktop and
  list-to-detail navigation with a Back control on phones. Keep standard
  Dex controls for Artifact search, Bot and type filters, and Version selection.
  Primary phone actions use 44px touch targets. The Chat header has no Session
  Artifacts popover; the unified More menu opens `/artifacts` filtered to the
  current Bot. Keep the preview stage clean: use the information popover to
  explain script execution and the platform's isolation limits. Keep Source
  available without running scripts. See
  [the Artifact contract](docs/dev/files.md#artifacts-and-file-delivery).
- **Settings.** Group settings in single-layer `Panel` / `InsetCard` surfaces.
  Use the 38 × 22px
  round-thumb Switch from the shared skin (E10). Keep four Global Settings areas (`General`,
  `Providers`, `Runners`, and `About`). On desktop Web, open Settings directly
  at General. Show horizontal Settings tabs at the top of the main pane.
  Keep global navigation and Bots visible. Below 40 rem, open `/settings` as one list of four destinations, then push General, Providers, Runners, or About
  with a Settings back control. Render `AppearanceSegments` as a 3-column
  card selector (`System` / `Light` / `Dark`). Use 44px touch targets on
  Settings pages and 52px touch rows on the Bot Profile `CapabilitiesSection`.
  Show Providers and Runners as compact lists. Keep errors and recovery actions
  together. Use one Add provider action for API and CLI. Use a dialog for Provider forms and a bottom sheet below 40 rem. Keep Quick Connect inside Add Runner. Open Runner forms in
  a 480px right drawer. Below 40 rem, use a full-screen sheet.
  Keep Bot defaults and a compact Workspace row in native clients.
- **Integrations.** Use `Tools | Events | Skills | Secrets` in shared
  Integrations. Keep the four Bot tabs for MCP, Skills, Plugins, and Secrets.
  Group MCP and plugin services in Tools. Open Manage Plugin from Tools or Events.
  Use Events for subscriptions
  and Tools for operations that Bots can call. Label subscription actions
  `Add Event`, `Edit Event`, and `View Event`. Keep `/settings/secrets` and
  `/b/$botId/secrets` as redirects to the Secrets tab. Use a single-layer
  `rounded-dex-group` surface (`WorkbenchSurface`) for lists, forms, and empty states
  instead of nested `Tray` + `InsetCard` shells. Align the segmented tabs,
  search input, category select, and desktop primary action button on one
  32 px control height and `rounded-dex-field` radius (`rounded-dex-row` for compact row
  actions), placing the desktop primary action in the content header row
  aligned with the list right edge while keeping a 44 px icon-only button in
  the mobile header. Lead the MCP view with search, status pills (`All`,
  `Attention`, `Off`), and server rows. Show the issue count on the Attention filter.
  Keep errors and recovery actions on the affected rows. Collapse official presets behind an
  explicit toggle unless searching or filtering by category.
- **Bot Profile.** Render Bot settings (`/b/$botId/bot`) as a single-column
  profile page with no top sub-navigation bar: avatar, name, model, Instructions,
  inline Channels (drilling into per-channel setup), one Capabilities row
  (drilling into Bot Integrations, which stays inside the Bot and shows
  inherited shared entries alongside Bot overrides), and Delete. On phones,
  show the Bot name and current page in the bar. Keep model selectors beside
  their labels. In the Bots list, show activity and unread counts. Show model
  IDs when filtering. Show clickable
  `Bot / Settings / Page` breadcrumbs on both Web and native shells.
- **Board.** Use one large serif title and one line of counts without cards or dots.
  Compute Needs you, In progress, and Completed or In review counts from
  live Board data. Render each group with a flat section heading above a
  single-layer `InsetCard` (no outer `Tray` wrapper). Align the group edges.
  Put batch actions such as Mark all done in the card footer.
  On desktop (`lg:`), render a Stitch master-detail split: a
  `380px` left task list column (with `QuickAddTask`, `Needs you`,
  `In Progress`, `Up Next`, `Updates`, and collapsed `Completed` groups) beside
  a right-hand `TaskDetailPane` driven by `?task=<key>`. On narrow viewports,
  show the single-column list and navigate directly to `/board/$taskKey` (with
  a sticky bottom `Open session` primary action). Keep one visible `Board`
  heading on desktop (`#page-title` in the list column, empty pane title bar)
  and a centered `Board` header on Mobile Web. Add a `Filter by Bot` dropdown
  (`?bot=<id>`), a mobile 2-column bulk action bar, a 44px quick-add input, and
  the `ReasonTag` dot marker.
- **Task Detail.** Place a compact Status & Action Bar at the top (Status,
  Assignee Bot, Board state pill, Delivery session, Stop delivery, Updated time,
  and short attention/next-check facts). Place the Blocker banner at the top of
  the main column, followed by a standalone Brief card (Result, Goal, Acceptance
  criteria) that collapses long briefs by default with an explicit toggle, and a
  unified Activity Stream (pinned Composer with a single **Send** button above a
  newest-first Timeline). When context exists (sessions, links, or deliverables),
  use a wide page with a `20rem` right context rail at `xl` and above; otherwise
  keep the default single-column width.
  Show **In Review** as the current status only after the Task Session submits
  its result. Omit it from the list of transitions. Use the question card for
  explicit answers. **Send** in the Timeline leaves open questions unchanged.
  Group sections in `dex-group` cards (`rounded-2xl` /
  `dex-touch:rounded-dex-group`), show at most one `StatusBadge` for an exception,
  and keep 44px touch targets.

## 7. Motion and verification

Status badges use compact motion-free markers. Buttons may show a pressed
translation and a state transition. Running indicators may animate only when
motion is allowed. Every state change must remain visible when reduced motion is
enabled.

- Motion must communicate spatial continuity or state change only. Avoid
  decorative entrance animations. Respect `prefers-reduced-motion`.
- Follow [verification](.agents/rules/testing.md#checks) for Web checks,
  screenshots, and native-host and keyboard checks.
- Static gates run with `mise run check web` (and `mise run check native` for
  Go). The Web guard rejects bare status colors, business-layer platform
  branching and direct dialog imports outside overlay owners. The design
  lint (`check-design-lint.ts`, §3) checks type, layout, motion, inline
  styles, emphasis attributes and focus replacements. Run `--self-test`
  for its positive and negative fixtures.
- Browser contracts run with `mise run e2e tests/design-contract.e2e.ts`,
  and in CI for every UI change (check-fast `design-contract` job). The suite
  checks focal accents (title tier, background layers, ≤1 accent action),
  keyboard focus rings, reduced-motion durations, production absence of the
  design preview, mobile touch targets, overlay
  focus restoration, and sidebar geometry: at 180 / 260 / 380 widths and the
  52px rail, first-column centers and text starts agree across Board, Bot,
  Quota, and Settings rows within 1px, nav/footer rows hold 36px and Bot rows
  hold 40px (44px in the tablet drawer), and the
  sidebar contains no Sessions list. Phone tabs and Back links use targets of
  at least 44px.
- The development-only preview at `/design-preview` (dev server only, E6)
  composes the shipped primitives for token/density review; it is not a
  shipped route and no production test depends on it beyond its absence.
- Native size and shell contracts run with `mise run check native` and
  `go test ./apps/native/...`.

## 8. Stitch handoff and review order

The Stitch project record lives in [docs/design/stitch.md](docs/design/stitch.md). It names project `18294366411382169392`, the canonical link, the screen matrix, and the source token file. Screen IDs and versions must be copied from Stitch after each generation.

Run token generation and token/contrast/layout lint first. Download Stitch HTML and screenshots second, then run Playwright color, contrast, viewport, and overflow checks. Run the real-device matrix last. VoiceOver, TalkBack, Dynamic Type, safe areas, keyboard, rotation, and system Back remain device checks.

The four Stitch color roles are `dark.background`, `dark.card`, `orange-solid`, and `orange-tint`. They must resolve through `apps/web/theme/tokens.json` and generated Web CSS and Native Go files. A mismatch blocks approval until the screen is regenerated or its HTML is corrected.

## 9. Shared kernel and platform Shell contract

The shared product kernel owns product state and stable Action IDs. The platform Shell owns OS chrome, Back dispatch, overlays, and host capabilities. Business components consume capabilities and contracts. They do not branch on platform names.

Web owns routes. NSGo owns the negotiated phone tabs and wide native sidebar. Native supplies safe-area geometry. Android owns system Back. macOS owns window controls, menu commands, and external URL handling. Use the existing `dexHost` bridge for host operations. Show the user why an action is unavailable.

Back closes an open overlay first. If no overlay is open, Web opens the parent route. The [bridge fixture](docs/fixtures/host-bridge.json) records the current message samples. Keep platform WebView operations and legacy messages separate from the thin shell dispatcher.
