---
name: dex-design
description: Design and visual quality workflow for vaayne/dex across Web (apps/web) and native clients (apps/native via nsgo). Use when designing, building, refactoring, or auditing any Dex UI screen, component, theme token, or native shell interaction.
---

# Dex Design Skill

Use this skill for UI design, component work, theme updates, and visual reviews
in `vaayne/dex`. If this skill conflicts with a repository rule in
`.agents/rules/` or `apps/web/AGENTS.md`, the repository rule wins.

## Source of truth

Read these files before changing any UI:

1. [Web UI rules](../../../apps/web/AGENTS.md) for shadcn/Base UI and lint guards.
2. [DESIGN.md](../../../DESIGN.md) — `Radix Colors semantic tokens` visual direction,
   WCAG AA token mapping, and cross-platform review rules.
3. [docs/design/prototype.html](../../../docs/design/prototype.html) —
   in-memory reference-only proposal for visual exploration (never overrides
   shipped routes or host handshakes).

For changes to routes, state, host handshakes, or previews, read the
[Web client contract](../../../docs/dev/web.md).

## Non-negotiable constraints

- **Foundation**: Compose existing components in `apps/web/src/components/ui/`
  (`shadcn/ui` on `@base-ui/react` + Tailwind v4). Use `Button` for actions
  and `StatusBadge` for task and session state labels. Do not add new UI
  libraries, icon packages, or literal `canvas`/`surface` token aliases.
- **Containers**: Place pages inside `FramedPage` or `MainPane` from
  `apps/web/src/components/page.tsx`.
- **Tokens**: Use shipped semantic color tokens (`sidebar`, `background`,
  `card`, `primary`, `muted-foreground`) and keep the stock Tailwind scale for browsers
  and macOS. Use generated touch sizes on iOS and Android at every width.
  Under `.dex-mobile`, group `bg-card` rows on `bg-sidebar` and use semantic
  utilities such as `dex-touch:text-dex-body` and `dex-touch:rounded-dex-group`.
- **Primary accent**: Use official Radix indigo step `indigo.9` for primary interaction color
  with AA-compliant `primary-foreground` (`#fffbf4` light / `#150a07` dark)
  strictly for primary actions and human-in-the-loop approvals.
- **State labels**: Keep status text visible beside a shape marker. Map business
  states through the shared `StatusBadge` vocabulary so Web and native reviews
  can compare the same state semantics.

## Machine-checkable Spectrum contract

Web content uses exactly two density modes, `Pointer` and `Touch`. Never branch Web CSS or business components on iOS versus Android. HIG and Material differences belong in the `apps/native` shell, including title bars, menus, tabs, sheets, Back bridges, widgets, and touch chrome.

`Button` has one prop, `variant`, with this fixed mapping: `accent` → `data-emphasis="accent"`, `default` → `primary`, `secondary` → `secondary`, `outline` → `outline`, `ghost` → `quiet`, `destructive` → `negative`, and `link` → `link`. Every Button emits `data-slot="button"`. A visible screen may contain at most one `data-emphasis="accent"`.

`StatusBadge` tones are limited to `neutral`, `positive`, `notice`, `negative`, and `accent`. Keep badge text and status-dot classes separate. Text uses status text tokens. Dots use solid status tokens such as `bg-green-solid`, `bg-orange-solid`, and `bg-red-solid`.

## Implementation workflow

1. **Respect shipped contracts first**: Verify existing routes (`/bots`,
   `/b/$botId`, `/board/$taskKey`, `DexMobileTabs/1` 4 tabs) and native bridges
   before proposing layout changes.
2. **Apply visual hierarchy**: Map conceptual tiers to `bg-sidebar` (canvas),
   `bg-background` (surface), and `bg-card` (elevated) with `1px` borders.
   Collapse completed tool calls into compact rows; highlight only human
   approvals as focal cards.
3. **Verify** with the [repository checks](../../rules/verification.md) and
   the capture matrix below.

## Visual self-critique checklist

- [ ] **Cross-platform parity**: Check both Web (desktop and mobile) and native
  clients (shell views and `DexEmbedded/1` bridge) per the
  [cross-platform UI parity rule](../../rules/implementation.md#cross-platform-ui).
- [ ] **Focal discipline**: One primary focal anchor per screen.
- [ ] **Contrast (WCAG AA)**: Body, metadata, primary buttons (rest + hover),
  and tinted badges meet `>= 4.5:1` in Light and Dark modes.
- [ ] **Typography & wrapping**: Long CJK + English titles and paths wrap or
  truncate cleanly without clipping or horizontal overflow.
- [ ] **Edge states & keyboard**: Empty, loading, running, and error states are
  legible; focus rings and Escape handling work cleanly. Check focus return,
  pending saves, and the selected run IDs after a partial Board retry.
- [ ] **Motion and reach**: Compare reduced motion and 200% zoom. Keep the
  composer and actions reachable and text selectable. Check real mobile IME
  and native Quick Ask focus separately from Chromium.

See the [capture and verification matrix](../../../docs/dev/teapot-precision.md#browser-capture)
for fixture and device coverage.
