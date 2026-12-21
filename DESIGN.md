# Dex Design System

This document defines the visual direction, design roles, and cross-platform
review criteria for `dex` across Web (`apps/web`) and native clients
(`apps/native` on macOS, iOS, and Android via `nsgo`).

Shipped contracts remain authoritative:

- [Web client contract](docs/dev/web.md) for routes, state, and host handshakes.
- [Web UI rules](apps/web/AGENTS.md) for shadcn/Base UI and lint guards.
- Native shell handshakes and mobile tabs (Bots, Board,
  Integrations, Settings): [docs/dev/native-client.md](docs/dev/native-client.md)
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

**Type.** Use Newsreader Variable for display headings, Geist for the UI and
body text, and Geist Mono with a JetBrains Mono fallback for code and IDs.
See §5 for the display roles and CJK fallbacks.

**Surfaces and layering.** Use `sidebar` for the workspace ground, `card`
for the main canvas, `background` for trays, and `popover` for floating
overlays. On desktop in a standalone browser, inset the main canvas and
apply `rounded-3xl` and `shadow-pane`. Mobile, embedded hosts, and macOS
vibrancy use a full-bleed canvas. Use a shared `Tray` to group content and
an `InsetCard` for each raised paper card inside the tray. Use a surface
step, hairline, and role-specific shadow to show the layers. Give each
core screen a display-tier title (at least 24px at weight 560 or higher)
and two distinct background layers. Below 640px, use one centered page
title in the 56px header and hide the content heading visually.

**Actions and selection.** Use a vertical tomato gradient on primary buttons.
Use a tomato tint and dark tomato ink for current sidebar rows. Use a warm
neutral well for hover. Reserve the accent variant for one action per screen
or modal context. Apply skins in `apps/web/src/styles.css` through
`[data-slot]` and `[data-emphasis]`. Keep the stock primitives in
`apps/web/src/components/ui/*.tsx` intact.

**State and avatars.** Use step-9 dots and step-3 tints for status. Keep the
text or shape that identifies each state. Give Bot avatars 20px inline on
desktop, 24px in lists, and 40px on touch hosts.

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
and gives drawer rows at least 44px. The native touch tier keeps its
generated metrics (34/700 tab-root title, 17 body, 15 detail, 13 section,
12 caption, 52px minimum rows, 44×44 targets); rows may grow or wrap when
text enlarges, never crop focus or body text.

### Sidebar, Chat, Board, and Settings geometry

**Sidebar and drawer.** Bots and Sessions are peer groups. Sessions stack
Needs you, Running, Unread, Recent (empty groups hidden, Recent capped at
five, All sessions pinned at the bottom); search, workspace navigation, and
the create-Bot action stay. Session grouping itself follows the B scheme in
the sidebar session-groups work; the geometry below is shared. On desktop,
expanded Bot, Session, and All sessions rows all use 8px side padding, a
20px first column, a 10px column gap, and 36px height, so body text starts
46px from the sidebar's inner edge at every sidebar width (180–380). Icons
center in the first column; status glyphs are 14–16px. Touch keeps 40px
avatars but the same equal-width first column at a 12px gap, and safe areas
count once. Every row shares the selected ground and radius. Level-1 group
titles (Bots, Sessions) sit at 14/600 aligned to the first column's left
edge, 16px above and 8px below; level-2 group titles are 12/500 in metadata
ink, 12px above and 4px below, with the count tight after the title. There
is no subgroup rule line or extra indent; the two group titles align with
each other, and so do the two body columns. Only Bot rows show avatars.
Sessions lead with one primary status glyph — amber for pending, an error
symbol for failed, an arc for running (static under reduced motion), a dot
for unread, a low-emphasis clock for recent — with shape and accessible
name, never color alone. The collapsed rail keeps a recognizable name hint
and keyboard access per row. Unread's title row carries mark-all-read;
per-row actions never shift the title, and touch never depends on hover.
Session titles prefer the user-named or readable title, then a short task
summary, then a localized name with number; tool JSON, command arguments,
and internal reports are never default titles. Show the Bot name only to
disambiguate duplicate titles (plus number if still duplicated); full title
and ownership stay available in details and accessible names. User naming
is preserved and history is never rewritten.

**Chat.** Prose is the Spectrum Body style (14px at a 150% line height,
170% for a CJK-dominant message — Dex selects per message by character
share, so mixed or very short messages may keep 150%);
blocks sit 12px apart, lists keep a 4px item rhythm, and headings step
16px from the previous block but only 8px from their own text. Tool steps,
times, and usage stay in the Detail tier (12px medium metadata ink), so
body, tool information, and metadata never share one voice. The message column and composer share one container boundary at
the 760 and 1280 reading widths: 16px side padding on narrow panes, 24px on
wide ones. Rows inside a turn sit 8px apart; turns sit 24px apart. User
messages align right, replies left; time, tools, and progress stay in the
auxiliary tier with the single-line running step, visible failure, and
expand control. The composer radius is 24px. The chat header carries
session identity without a second content title, and a side panel only
recomputes available width.

**Board and Settings.** Standard and wide content containers cap at 816 and
1120, measured on the available content area excluding side navigation,
with 24px horizontal padding (16px narrow). Leave 24px from the title to
the first block and 12px from a group title to its cards. Cards are 16px
radius on desktop and 20px on touch, with 16px inner list padding and one
shared hairline between adjacent rows; titles, card edges, and page
toolbars share the content boundary. Board task titles are the row's
primary text (number, owner, time secondary), desktop rows at least 44px
with columns aligned across groups. Board shows a single visible
"Board" title (the content heading); its pane title bar keeps only the
keyboard hint and bot filter actions, never a second heading. Needs you is the page's one
high-attention group — a section dot plus the per-row reason tag carry it,
with no left bar, so its card edge aligns with every other group's, and
narrow screens wrap secondary fields first.
Settings labels share one start edge, controls share a right edge, desktop
rows are at least 52px, and the hint sits 4px under its label; cramped
widths move the control below without shrinking its target. Embedded pages
never repeat a title the native shell already shows.

### Core rules (Do / Don't)

- **Do** separate hierarchy with the canvas / surface / elevated roles above,
  mapped to shipped semantic tokens. Do not create literal `canvas` or
  `surface` token aliases in `apps/web`.
- **Do** keep one primary action per screen. Reserve the accent variant for
  the primary action or human approval. Use warm neutral steps or status
  tints for other elements.
- **Do** use the shared `Button` primitive for actions. Use `StatusBadge` for
  durable state labels. Status badges include a text label and a shape marker,
  so status remains readable without color.
- **Do** map task and session states to the shared status vocabulary. Keep
  business components responsible for labels and actions, while primitives own
  tone, spacing, focus, and contrast.
- **Do** render live reasoning and tool steps as a flat, single-line `Trace`
  timeline. While a turn runs, show only the latest step as one fixed-height
  row (single-line preview; a live thought previews its first line instead of
  streaming open) and collect earlier steps behind a compact `+N earlier steps`
  disclosure, so new steps never shift the layout below; the tail row enters
  with a short fade/slide (disabled under `prefers-reduced-motion`). Failed
  steps are never hidden: they stay in the flow, collapsed, and the disclosure
  label counts them (`+N earlier steps · M failed`). Keep the disclosure's open
  state as new steps arrive. Group consecutive read-only exploration steps within
  each part of the trace. Show failed tools as red rows with details available
  on demand. Collapse finished turns before a non-empty final answer into a
  single-layer `TurnFold` summary. Keep human-approval steps, child cards, task
  cards, and deliverable cards outside disclosures.
- **Do** use the shared Tray and InsetCard for nested surfaces. Use the
  approved semantic gradients and the named scale. Avoid arbitrary pixel sizes (`text-[13px]`) or palette colors (`bg-blue-500`).
- **Don't** lock iOS or Android tablets to a phone layout. Pick Mobile, Pad, or
  Desktop tiers from the available window size and keep touch-first ergonomics
  on touch devices.

## 3. Platform decision rules and machine-checkable contracts

The former "80/20" split is retired. It named owners but never decided a
conflict. The rules below decide by scenario. Color is never decided per
platform: every surface consumes the same generated Radix semantic tokens
(§4), so Spectrum, HIG, and Material supplies patterns and interaction
behavior, never a second palette.

| Scenario                                                                        | Governing source                                                     | Dex rule                                                                                                                                                                                                                          |
| :------------------------------------------------------------------------------ | :------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Shared Web content (browser chrome-less pages and the `DexEmbedded/1` canvas)   | Adobe Spectrum semantics (component states, focus behavior, density) | shadcn/Base UI primitives on generated tokens; Newsreader display, Geist UI, and Geist Mono; exactly two densities, `Pointer` and `Touch`. Web CSS and business components never branch on iOS vs Android.                        |
| macOS native shell (title bar, menus, vibrancy, window)                         | Apple HIG                                                            | NSGo/AppKit owns chrome; the canvas keeps actions, filters, and section headings and never repeats a title the shell shows.                                                                                                       |
| macOS/iOS/iPadOS native shell views (tab bar, sheets, safe areas, Dynamic Type) | Apple HIG                                                            | HIG interaction and accessibility requirements win over Web patterns; touch tier sizes come from tokens (44pt targets, 52pt rows).                                                                                                |
| Android native shell (Back, navigation, widgets, TalkBack)                      | Material Design 3                                                    | Material navigation/Back behavior owns the shell; the canvas keeps the shared Web rules above and receives only host signals through the bridge.                                                                                  |
| Embedded boundary                                                               | Dex contracts (§6, native-client.md)                                 | One canvas per workspace; shell chrome is never duplicated inside it; the host sends appearance, safe-area, keyboard, and Back signals — product data stays in Web state.                                                         |
| Conflict between sources                                                        | Priority order                                                       | Platform interaction and accessibility requirements (HIG/Material/WCAG) beat upstream visual patterns, which beat Dex preferences. A Dex preference that overrides a platform requirement must be recorded below with its reason. |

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

### Five-domain audit

Each domain lists the upstream source, the current state on `main`, the rule
Dex adopts, recorded exceptions, and the check that verifies it. _"Lint"_
means `.mise/scripts/check-design-lint.mjs` (web and `--native` modes, wired
into `check-web` and `check-native-colors`, with `--self-test` fixtures);
_"color checks"_ means `check-css-colors.mjs` plus `check-native-colors`;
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

| ID  | Decision                                                                                                                                                                                           | Class and source                                                                                                                                                | Landing point                                                                                                                                                               | Verification                                                                                           |
| :-- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | :----------------------------------------------------------------------------------------------------- |
| T1  | Font sizes only from the Major Second scale (10/11/12/14/16/18/20/22/25...); 15px is not a Spectrum size                                                                                           | O — [Typography system](https://spectrum.adobe.com/foundations/typography/typography-system#font-size): "Custom text ... should use a font size from this list" | Chat body stays 14px; headings take scale sizes                                                                                                                             | Lint bans arbitrary font sizes; `leading-normal` prose contract test                                   |
| T2  | Body/Code line height 150% (170% CJK); Heading/Title/Detail use the tighter default line height                                                                                                    | O — [Typography system](https://spectrum.adobe.com/foundations/typography/typography-system#line-height)                                                        | Markdown prose `leading-normal`; a CJK-dominant message (≥30% CJK characters, min 8) adds `.dex-prose-cjk` (1.7) to prose and code blocks; user bubble keeps its own rhythm | Browser contract measures an English reply near 1.5 and a Chinese reply near 1.7                       |
| T3  | Title style (bold) for need-to-know text: file/task names, cards, panels; Detail is smaller, medium weight, muted                                                                                  | O — [Typography system](https://spectrum.adobe.com/foundations/typography/typography-system#type-styles-1)                                                      | Markdown h1/h2 bold; Board section titles 16px display; metadata/hints Detail-medium                                                                                        | Design-contract title/colour checks; review                                                            |
| L1  | Layout spacing tokens are the geometric set 1...96; smaller = tighter, larger = more independent; fixed 8px-multiple grids are rejected                                                            | O — [Layout spacing](https://spectrum.adobe.com/foundations/layout-and-structure/spacing/layout-spacing) ("Why not a fixed grid?")                              | Paragraph/block rhythm 12px, list items 4px, sections 24px; lint token set                                                                                                  | `check-design-lint` spacing-literal + spacing utilities; self-test fixtures                            |
| C1  | Component-internal spacing uses per-component semantic values; density steps collections/containers by one token                                                                                   | O — [Component spacing](https://spectrum.adobe.com/foundations/layout-and-structure/spacing/component-spacing)                                                  | Pointer/Touch densities (E3); 10/14px inside components only (E9)                                                                                                           | Lint distinguishes literals from utilities; self-test fixtures                                         |
| C2  | Containers separate by background step, border without fill, or spacing (least emphasis); emphasized/shadowed containers sparingly, generally one group per page; padding by size 8/12/16/24/32/40 | O — [Containers](https://spectrum.adobe.com/foundations/layout-and-structure/containers)                                                                        | Use `shadow-pane` on the desktop canvas. Use `shadow-inset-card` on InsetCard inside Tray.                                                                                  | Lint reserves `shadow-card` for approved floating surfaces. Check tray and pane layers in the browser. |
| A1  | High-attention elements sparingly; only one element or group high per page; shadow and high-contrast colour both spend attention                                                                   | O — [Attention hierarchy](https://spectrum.adobe.com/foundations/composition/attention-hierarchy)                                                               | Give Needs you a dot and reason tag. Use a tomato tint and a 3px marker for the current sidebar row. Use `shadow-composer` for the floating composer.                       | Check Board alignment, sidebar selection, and Chat focus in captures.                                  |
| B1  | Button states default/hover/down/keyboard-focus/disabled; focus = hover visual + ring; side padding = half the height; pending only for quick actions                                              | O — [Button](https://spectrum.adobe.com/web/rsp/components/button)                                                                                              | Use a tomato gradient, a `primary-highlight` top edge, and `shadow-primary` for primary and accent buttons. Add press feedback and a focus ring.                            | Check the focus ring and at least 4.5:1 text contrast across the gradient in every state.              |
| B2  | Text field states default/hover/focus/disabled/error; every field labelled; help text is not placeholder text                                                                                      | O — [Text field](https://spectrum.adobe.com/web/rsp/components/text-field)                                                                                      | `form` fields and model pickers: border ground, hover boundary, focus ring, error ring                                                                                      | Contract tabs to a visible ring; review                                                                |
| B3  | Switch states incl. hover/down/focus/disabled/on; emphasized in settings forms; no indeterminate state                                                                                             | O — [Switch](https://spectrum.adobe.com/web/rsp/components/switch)                                                                                              | Style the 38 × 22px track and round thumb in the shared slot skin (E10). Use tomato on the checked track. Keep a 44 × 44px touch target.                                    | Check lint fixtures, track size, touch target, and Light and Dark states.                              |
| B4  | Badges are non-interactive, text-labelled, and single per item; colour reinforces, never replaces, text                                                                                            | O — [Badge](https://spectrum.adobe.com/web/rsp/components/badge)                                                                                                | Board rows keep one reason/status tag; `StatusBadge` unchanged                                                                                                              | Existing badge contracts; review                                                                       |
| D1  | Chat: body vs tool vs metadata voices, turn grouping, composer hierarchy                                                                                                                           | D — from T2/T3/L1/A1 applied to a transcript; Spectrum sets no chat page                                                                                        | Markdown rhythm, Detail metadata footers, composer focus                                                                                                                    | Before/after captures; prose contract                                                                  |
| D2  | Sidebar: current Bot/session is wayfinding (medium attention), hover one step below selected                                                                                                       | D — from A1/C2; no Spectrum sidebar page                                                                                                                        | `current` well + semibold; keyword focus rings on session rows                                                                                                              | Sidebar geometry contract                                                                              |
| D3  | Board: task title primary, key/owner/time secondary, columns share one title start                                                                                                                 | D — from T3/L1/A1; Dex Board layout is shipped (§6)                                                                                                             | Row lead alignment, blank lead on Needs-you rows                                                                                                                            | Contract aligns card edges across groups                                                               |
| D4  | Settings: headings and whitespace group rows; explanations sit under their heading, not beside it                                                                                                  | D — from L1/T3; help-text placement follows B2's principle                                                                                                      | `Section` caption on its own line; `SettingRow` hint as Detail                                                                                                              | Screenshots; settings e2e                                                                              |
| E7  | Component sizes (44px targets, 52px rows, 816/1120, 760/1280) stay Dex 4px measures                                                                                                                | E — recorded above                                                                                                                                              | Lint size grid, messages say Dex                                                                                                                                            | Lint self-tests                                                                                        |
| E8  | No 2.25x button minimum width                                                                                                                                                                      | E — recorded above                                                                                                                                              | Dense toolbars keep label-sized buttons                                                                                                                                     | Review                                                                                                 |
| E9  | 10/14px component steps in Tailwind utilities only                                                                                                                                                 | E — recorded above                                                                                                                                              | Lint `TW_SPACING_PX`                                                                                                                                                        | Lint fixtures (`p-2.5` pass, `mt-[10px]` fail)                                                         |
| E10 | Shared slot skins and default Switch optics                                                                                                                                                        | E — recorded above                                                                                                                                              | Exact selector in `styles.css` and 38 × 22px track                                                                                                                          | Lint fixtures and browser contract                                                                     |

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
| `shadow-pane`       | `--dex-shadow-pane`       | Inset main canvas in a standalone desktop browser                  |
| `shadow-inset-card` | `--dex-shadow-inset-card` | InsetCard in a Tray                                                |
| `shadow-composer`   | `--dex-shadow-composer`   | Floating Chat composer                                             |
| `shadow-primary`    | `--dex-shadow-primary`    | Primary and accent button skin                                     |
| `shadow-card`       | `--dex-shadow-card`       | Provider model listbox, jump-to-latest button, and activity island |

Use the `overlay` roles for scrims and the generated `vibrant-*` roles for
macOS vibrancy chrome.

### Enforcement

`mise run check web` (including the PostCSS-based
`.mise/scripts/check-css-colors.mjs`, which parses every tracked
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

- Use `font-display` for large page titles, the Chat welcome heading,
  Board group titles and KPI numbers, and Markdown h1–h3. The
  `--font-display` stack starts with `Newsreader Variable`, then uses
  New York, Iowan Old Style, Georgia, Songti SC, STSong, Noto Serif CJK SC,
  and the system serif fallback.
- Use `--font-sans` for forms, buttons, sidebar rows, body text, and Trace.
  The stack starts with Geist Variable and uses system CJK sans faces.
  Use 170% line height for CJK-dominant Chat prose.
- Use Geist Mono Variable with JetBrains Mono fallback for commands, code,
  logs, IDs, and shortcuts. Use `tabular-nums` for counts, durations, and
  timestamps. The native shell uses its system font for its own chrome.
- **Scale and density**: Density and window size are separate axes. Density
  (`Pointer` or `Touch`) is selected by host and input — browsers and the
  macOS embedded canvas are Pointer at every width; iOS, iPadOS, and Android
  embedded canvases are Touch at every width — while Mobile/Pad/Desktop
  size tiers (§6) follow the available window size. Web CSS never branches
  on the operating system.
  - Keep Desktop compact. Pointer hosts use 14px body text and the existing
    Tailwind scale.
  - Touch hosts use the generated touch tier: a 34/700 title on tab roots,
    17/600 row names, 17 body, 15 detail, 13 uppercase section labels and 12
    captions. Use points in native views and CSS pixels under `.dex-mobile`.
    Keep inputs at 16 or larger and primary targets at least 44 × 44. Use a
    52 minimum row height, 40 avatars and search fields, 12 field and avatar
    radii, and 20 group radii.
  - The native shell owns tab titles. The embedded canvas keeps actions,
    filters, navigation and section headings, including General in Settings.

## 6. Cross-platform shell parity

The [native client contract](docs/dev/native-client.md#native-first-boundaries)
sets the order of the shell and workspace changes.

- **Unified responsive shell:** Web and native (`apps/native`) use the same
  three size tiers across macOS, iOS, iPadOS, and Android:
  - **Mobile** (`width < 640` or `height < 500`): iOS and Android show bottom
    tabs for Bots, Board, Integrations, and Settings on root pages. Web keeps
    the top-left toggle; below `sm` it opens a full-screen navigation sheet.
  - **Pad** (`640 <= width < 1024` and `height >= 500`): iPad and
    coarse-pointer Web dock a fixed 340pt/px sidebar on the left beside the
    page. Other platforms keep a docked or covering navigation path.
  - **Desktop** (`width >= 1024` and `height >= 500`): a docked sidebar. On
    macOS, let NSGo own the title bar, menus, and window material. Keep the
    main pane and narrow drawer opaque.
- **Mobile / iPhone:** Show `< Bots` back on both Main and child Chat. The
  centered two-line Chat header trigger (`Bot name` plus `Main chat` or the
  session title) opens the Sessions bottom sheet: grab handle, `<Bot> sessions`
  title, primary `New session`, `Search sessions`, and `All sessions` /
  `Needs you` / `Running` filter chips. Show one trailing `More (...)` menu with
  shipped actions only (`New session`, `Artifacts`, `Bot settings`, and
  `Remote desktop` when available). Show one `+` (`Create Bot`) on the Bots root
  header. The mobile Web drawer keeps an anchored footer (CLI quota, workspace
  switcher, Settings) below `All sessions`. Mobile headers use 56px (`h-14`).
- **Pad / iPad:** Use a 340pt touch sidebar at the minimum and default width,
  inside the 320-360pt band. Collapse it in landscape and persist the portrait
  state without rebuilding the embedded WebView. Show Workspace roots (`Bots`,
  `Board`, `Integrations`, `Settings`). On Settings routes, show inline
  `General` / `Providers` / `Runners` / `About` sub-navigation inside the
  sidebar.
- **Desktop / macOS:** Collapse the sidebar into a 64pt Icon Rail with an
  expand toggle, four workspace roots, Bot avatars, and a bottom quick switcher.
  Use a 288pt narrow drawer and show `⌘1`-`⌘4` shortcut hints on the workspace
  roots.
- **Android Phone & Tablet:** Android Phone uses 48dp targets
  (`shellSizes(cx).Target`), no orphan header divider, and parent/task metadata
  inside the Sessions sheet. Use real Chat actions: `Artifacts`, `Runner` when
  available, and a `⋮` More menu with `New session` and `Bot settings`. Android
  Tablet uses an 84pt labelled Material 3 rail with an active pill and an
  unclipped badge, plus a `collapse-drawer` / `open-drawer` toggle at 1280px.
- **Workspace:** On iOS and Android, restore the last route per workspace.
  On first launch, open Bots in the Mobile tier. Otherwise, open Main Chat. Keep one warm
  `DexEmbedded/1` canvas per workspace for Chat, Board, Task Detail,
  Integrations, and configuration, and keep it mounted across window resizes
  and orientation changes. Hide it on the native Bots and Sessions pages. Do not
  show a second sidebar, tab bar, or title bar. Keep Quick Ask on the native
  palette.

### Screen layout parity

- **Bot identity.** Web and native use the same avatar for each Bot: the
  mascot or uploaded image the Bot chose in its settings, else the mascot its
  ID hashes to, with the Dex teapot for the default Bot. Show the avatar beside
  Bot names in the sidebar, Bots list, Chat header, Board rows, and Task Detail.
- **Bots.** Use 40px touch avatars, 52px touch rows, and an inline client-side
  `Search bots` filter over `name`, `modelId`, and `provider`. Show the real
  `bot.activity` summary with a `Running` pulse badge, 44px header buttons, and
  row-shaped loading skeletons. Keep one `+` (`Create Bot`) on the Bots root
  header.
- **Sidebar and drawer.** Use a warm paper search field with a shortcut hint.
  Give current rows a tomato tint, stronger text, and a 3px tomato bar at
  the left edge. Use `ScrollFade` at scroll edges. Hide its fade when a row
  has visible keyboard focus. Put Search above the four
  global views: Board, Automations (`/automations`, with `?bot=$botId` filter),
  Artifacts, and Integrations. Put Create Bot in the Bots section title. Keep
  Bot row positions fixed and minimal: show only `[BotAvatar] [name] [status dot]`
  (no inline `+` or `⚙` buttons; native desktop keeps a right-click context
  menu). The status dot reflects only that Bot's Main session: `needs` when Main
  waits for the Owner, asks a question, or is stalled, and `working` while Main
  runs or queues input; child sessions, Tasks, and Automations never light it.
  Put Sessions below Bots in the expanded sidebar and drawer as parallel
  first-level groups with identical headings. Inside Sessions, Needs you →
  Running → Unread → Recent are secondary subgroups — lighter headings that
  carry a count, at the same left edge as the rows (no extra indent or rule)
  — derived from the session activity data. Hide empty subgroups, show at
  most five Recent visits, and
  put All sessions at `/sessions` as the Sessions group's own bottom entry
  (pinned below the scrolling groups on Web, last inside the group on
  Native). A Session appears in only its highest-priority subgroup: Needs
  you holds open questions and failures; Running holds in-progress turns;
  Unread holds finished results the Owner has not read. Tasks never appear
  as Session rows — Task state stays on the Board, out of Needs you.
  Rows are a single line — status glyph plus title. Bots rows keep the Bot
  avatar; Session rows never repeat it. The glyph occupies a column exactly
  as wide as the Bot avatar and titles start where Bot names start, on Web
  and Native alike. Desktop geometry is shared by Bot, Session, and All
  sessions rows: 8px container inset, 8px row padding, a 20px first column,
  a 10px column gap, 36px row height, so titles start 46px from the sidebar
  edge on every surface (the mobile drawer grows rows to at least 44px).
  Native touch platforms use the theme touch sizes instead: a 40pt first
  column, a 12pt gap, and 52pt rows. When a title repeats across the visible subgroups the
  row also shows its Bot name (plus `#id` on the same Bot) as a low-emphasis
  subtitle so duplicates stay distinguishable without hover (the Bot name
  is always in the tooltip and accessible label). Unread rows can be marked
  read in place, one at a time or all at once from the Unread heading,
  without opening the Session. State is drawn as the glyph (the shared
  `SessionStatusGlyph` variant): a rotating arc in the primary ink while
  Running (static under reduced motion), a static orange ring for Needs
  you with an additional red corner dot for Failed, a blue dot for Unread,
  and a muted clock for Recent. Green never denotes Session state. The
  compact rail and Pad rail show the same grouped glyphs as icon buttons in
  the same order below a divider under the Bots, with All sessions below a
  second divider.
  Anchor Settings and workspace switching in the footer. On a docked touch sidebar, that
  footer is an independent status area below a rule: CLI quota first, then the
  connected server/workspace row (with its connection dot) and Settings.
- **Session navigation.** Use the left sidebar and drawer for session
  navigation on Web and non-phone shells. Native phones use the Sessions
  bottom sheet (not a drawer) for session navigation.
- **Chat.** Show a teapot badge with a warm halo, a serif welcome heading,
  and a 2 × 2 grid of cards with live data or shortcuts in the empty state.
  Use warm oat user bubbles and warm paper code blocks with a header.
  Use `ScrollFade` at the transcript edge. Use a floating composer with
  `rounded-3xl` and `shadow-composer`. Put `QuestionCard` in a `Tray` with
  `InsetCard` surfaces and mono answer keycaps. After a successful save, show
  `Answer saved` before the card closes. Keep the receipt fully visible at
  390 × 450px. Use one left-aligned shell header where the Bot title is a
  `[BotAvatar + Bot name + ChevronDown]` dropdown menu across Main Chat, child
  Sessions, Task Sessions, Automation runs, and Bot sub-pages (`Main chat`,
  `Bot settings` with unsaved draft indicator, `Automations` with failure
  indicator, and `All sessions`). Child Sessions render `/ Session` (plus
  parent/origin metadata) after the Bot menu, and Bot sub-pages render `/
  Settings` breadcrumbs after it. On Chat routes, show **New isolated session** (`SquarePen`, all viewports), **Session
  artifacts** (`FolderOpen`, always visible on Chat routes, showing the count
  only when `> 0`, querying `includeDescendants=true`, and listing child
  Artifacts with their source Session title), and **Wide reading width**
  (`Maximize2` / `Minimize2`, Desktop only, synced with `dex-chat-width` and
  Settings → General under Appearance). Omit chat actions on other Bot sub-pages.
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
  Location opens an `AdaptiveOverlay` for Runner selection and project browsing.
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
  composer in the browser and the canvas. The composer uses a `rounded-2xl`
  two-tier card on desktop (`@lg/composer`) and a compact `rounded-2xl` bar with
  44×44 controls on narrow panes. Trace uses a muted pill collapsible trigger
  (`bg-muted/70`, `rounded-xl`) and a bordered live running step card
  (`rounded-xl border bg-card`).
- **Artifacts.** Put the global `/artifacts` directory between Automations and
  Integrations. Use a collapsible list beside the preview on desktop and
  list-to-detail navigation with a Back control on phones. Keep standard
  Dex controls for Artifact search, Bot and type filters, and Version selection.
  Primary phone actions use 44px touch targets. The Session artifacts popover
  lists Artifacts from the current Session and its descendant child Sessions
  along `parent_id`, with source Session labels for child Artifacts. Keep the
  preview stage clean: use the information popover to explain script execution
  and the platform's isolation limits. Keep Source available without running
  scripts. See
  [the Artifact contract](docs/dev/files.md#artifacts-and-file-delivery).
- **Settings.** Group settings with `Tray` and `InsetCard`. Use the 38 × 22px
  round-thumb Switch from the shared skin (E10). Keep four Global Settings areas (`General`,
  `Providers`, `Runners`, and `About`). On desktop Web, open Settings directly
  at General and show the `Preferences` sub-navigation inside the main left
  sidebar (no nested second sidebar). On Mobile Web (`< 48rem`), iOS, and
  Android, open `/settings` as a grouped navigation list (`Preferences`,
  `Infrastructure`, `About`), then push General, Providers, Runners, or About
  with a Settings back control. Render `AppearanceSegments` as a 3-column
  card selector (`System` / `Light` / `Dark`). Use 44px touch targets on
  Settings pages and 52px touch rows on the Bot Profile `CapabilitiesSection`.
  Keep a compact native Workspace row when embedded, and Bot defaults.
- **Integrations.** Put `MCP`, `Skills`, `Plugins`, and `Secrets` in the
  top-level `Integrations` directory and in each Bot's `Integrations` page as
  four tabs (`MCP | Skills | Plugins | Secrets`) so all capability extensions
  and secret configuration live in one place. Keep `/settings/secrets` and
  `/b/$botId/secrets` as redirects to the Secrets tab. Lead the MCP view with
  search, status pills (`All`, `Connected`, `Needs attention`), an attention
  banner when any server fails or needs OAuth, and connected server cards;
  collapse official presets behind an explicit toggle unless searching or
  filtering by category. Use 44px touch targets and an icon-only `+` button on
  narrow viewports; hide that button on embedded native mobile.
- **Bot Profile.** Render Bot settings (`/b/$botId/bot`) as a single-column
  profile page with no top sub-navigation bar: Profile & Model, Instructions,
  inline Channels (drilling into per-channel setup), one Capabilities row
  (drilling into Bot Integrations, which stays inside the Bot and shows
  inherited shared entries alongside Bot overrides), and Delete. Show clickable
  `Bot / Settings / Page` breadcrumbs on both Web and native shells.
- **Board.** Use one large serif title and three KPI cards at the top.
  Compute Needs you, In progress, and Completed or In review counts from
  live Board data. Use `Tray` and `InsetCard` for every group. Align the
  group edges. Put batch actions such as Mark all done in tray footers.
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
  `dex-touch:rounded-dex-group`), show one deduplicated primary `StatusBadge`,
  and keep 44px touch targets.

## 7. Motion and verification

Status badges use compact motion-free markers. Buttons may show a pressed
translation and a state transition. Running indicators may animate only when
motion is allowed. Every state change must remain visible when reduced motion is
enabled.

- Motion must communicate spatial continuity or state change only. Avoid
  decorative entrance animations. Respect `prefers-reduced-motion`.
- Follow [verification](.agents/rules/verification.md) for Web checks,
  screenshots, and native-host and keyboard checks.
- Static gates run with `mise run check web` (and `mise run check native` for
  Go). The Web guard rejects bare status colors, business-layer platform
  branching and direct dialog imports outside overlay owners. The design
  lint (`check-design-lint.mjs`, §3) checks type, layout, motion, inline
  styles, emphasis attributes and focus replacements. Run `--self-test`
  for its positive and negative fixtures.
- Browser contracts run with `mise run e2e tests/design-contract.e2e.ts`,
  and in CI for every UI change (check-fast `design-contract` job). The suite
  checks focal accents (title tier, background layers, ≤1 accent action),
  keyboard focus rings, reduced-motion durations, production absence of the
  design preview, mobile touch targets, embedded chrome ownership, overlay
  focus restoration, and sidebar geometry: at 180 / 260 / 380 widths and the
  52px rail, first-column centers and text starts agree across Bot, Session, and
  All sessions rows within 1px, and rows hold 36px (44px in the mobile drawer).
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

Web owns browser routing. iPhone and iPad own touch chrome, safe-area geometry, and Back. Android owns system Back and task or overlay dismissal. macOS owns window chrome, menu commands, and external URL handling. Use the existing `dexHost` bridge for host operations. Show the user why an action is unavailable.

Back closes an open overlay first. The Shell changes the route only after the overlay closes. The [bridge fixture](docs/fixtures/host-bridge.json) records the current message samples. Keep platform WebView operations and legacy messages separate from the embedded pane dispatcher.
