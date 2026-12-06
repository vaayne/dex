---
name: dex-design
description: Design and visual quality workflow for vaayne/dex across Web (apps/web) and native clients (apps/native via nsgo). Use when designing, building, refactoring, or auditing any Dex UI screen, component, theme token, or native shell interaction.
---

# Dex Design Skill

Use this skill for all UI design, component work, theme updates, and visual
reviews in `vaayne/dex`. If this skill conflicts with a repository rule in
`.agents/rules/` or `apps/web/AGENTS.md`, the repository rule wins.

## Source of truth

Read these files before changing any UI:

1. [DESIGN.md](../../../DESIGN.md) — visual language (`Teapot Precision`),
   color tokens, typography, Bot-First + Board-Auxiliary IA, and cross-platform
   rules.
2. [apps/web/AGENTS.md](../../../apps/web/AGENTS.md) — routes, shadcn/Base UI
   foundation, `oxlint/anti-slop` guards, and native host contracts.
3. [docs/design/prototype.html](../../../docs/design/prototype.html) —
   interactive Desktop, Mobile, and Quick Ask visual reference.

## Non-negotiable constraints

- **Foundation**: Compose existing components in `apps/web/src/components/ui/`
  (`shadcn/ui` on `@base-ui/react` + Tailwind v4). Do not add new UI libraries,
  icon packages, or custom token aliases.
- **Containers**: Place pages inside `FramedPage` or `MainPane` from
  `apps/web/src/components/page.tsx`.
- **Tokens**: Use semantic color tokens and stock Tailwind font-size and radius
  scales only. Never write raw colors (`text-[#fff]`, `bg-blue-500`) or
  arbitrary pixel sizes (`text-[13px]`) outside `ui/`.
- **Architecture**: Keep Bots as the primary workspace and Board as the
  auxiliary cross-bot overview. Maintain feature parity across Desktop and
  Mobile.
- **Primary accent**: Use the kiln-terracotta primary accent (`#B8502B` light /
  `#E06D44` dark) strictly for primary actions and human-in-the-loop approvals.

## Implementation workflow

1. **Confirm the mental model first**
   - Identify whether the change belongs to a Bot workspace (`/b/$botId`,
     sessions, routines), the auxiliary Board (`/board`), or a native shell
     surface (`apps/native/`).
   - Design Desktop (`1440px`) and Mobile (`390px`, `DexMobileTabs/1`)
     simultaneously. Never ship a Mobile screen as a shrunk Desktop layout.
2. **Apply the visual hierarchy**
   - Use `canvas` -> `surface` -> `elevated` elevation with `1px` subtle
     borders. Avoid heavy drop shadows on inline content.
   - Keep prose in native sans-serif and commands, tool names, logs, and
     timestamps in `JetBrains Mono` with `tabular-nums`.
   - Collapse completed tool calls into single-line capsules; render only
     human-approval prompts as bordered accent cards.
   - Ensure Mobile tap targets are at least `44×44px` and overlays adapt to
     Bottom Sheets on `dex-mobile`.
3. **Verify before finishing**
   - Run `mise run check:web` (types, `oxlint/anti-slop`, formatting, and tests).
   - For any visible UI change, run
     `mise run dev:screenshots -- <out-dir> [<before-dir>]` and inspect the
     generated screenshots directly.

## Visual self-critique checklist

Before marking any UI change ready for review, verify every item against the
rendered screenshots:

- [ ] **Focal discipline**: Only one clear primary focal anchor per screen; no
  competing solid primary buttons.
- [ ] **Surface clarity**: Light and Dark modes clearly separate `canvas`,
  `surface`, and `elevated` without muddy contrast or card-in-card nesting.
- [ ] **Typography & wrapping**: Long CJK + English titles, file paths, and
  timestamps wrap or truncate cleanly without clipping or horizontal scroll.
- [ ] **Edge states**: Empty states, loading states, running tool pulses, and
  error states are designed and legible.
- [ ] **Keyboard & accessibility**: Visible focus rings, Escape handling via
  existing dialog/overlay wrappers, and WCAG AA contrast.
- [ ] **Cross-platform feel**: macOS titlebar clearance and inactive dimming
  behave cleanly; Mobile respects safe areas and `>= 44px` touch targets.
