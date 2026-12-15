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

1. [apps/web/AGENTS.md](../../../apps/web/AGENTS.md) — authoritative routes,
   shadcn/Base UI foundation, `oxlint/anti-slop` guards, and native host
   contracts.
2. [DESIGN.md](../../../DESIGN.md) — `Teapot Precision` visual direction,
   WCAG AA token mapping, and cross-platform review rules.
3. [docs/design/prototype.html](../../../docs/design/prototype.html) —
   in-memory reference-only proposal for visual exploration (never overrides
   shipped routes or host handshakes).

## Non-negotiable constraints

- **Foundation**: Compose existing components in `apps/web/src/components/ui/`
  (`shadcn/ui` on `@base-ui/react` + Tailwind v4). Do not add new UI libraries,
  icon packages, or literal `canvas`/`surface` token aliases.
- **Containers**: Place pages inside `FramedPage` or `MainPane` from
  `apps/web/src/components/page.tsx`.
- **Tokens**: Use shipped semantic color tokens (`sidebar`, `background`,
  `card`, `primary`, `muted-foreground`) and stock Tailwind font-size and radius
  scales only.
- **Primary accent**: Use kiln terracotta (`#aa4124` light / `#ed8366` dark)
  with AA-compliant `primary-foreground` (`#fffbf4` light / `#150a07` dark)
  strictly for primary actions and human-in-the-loop approvals.

## Implementation workflow

1. **Respect shipped contracts first**: Verify existing routes (`/bots`,
   `/b/$botId`, `/board/$taskKey`, `DexMobileTabs/1` 4 tabs) and native bridges
   before proposing layout changes.
2. **Apply visual hierarchy**: Map conceptual tiers to `bg-sidebar` (canvas),
   `bg-background` (surface), and `bg-card` (elevated) with `1px` borders.
   Collapse completed tool calls into compact rows; highlight only human
   approvals as focal cards.
3. **Verify**:
   - Run `mise run check web`.
   - Run `mise run dev:screenshots -- <out-dir> [<before-dir>]` for Web
     before/after comparison, plus targeted Dark/mobile/native and keyboard
     checks when those surfaces change.

## Visual self-critique checklist

- [ ] **Cross-platform parity**: Check both Web (desktop and mobile) and native
  clients (shell views and `DexEmbedded/1` bridge) per the
  [cross-platform UI parity rule](../../rules/implementation.md#rules).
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
