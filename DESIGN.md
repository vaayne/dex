# Dex Design System (`Teapot Precision`)

This document defines the visual language, information architecture, and
cross-platform interaction rules for `dex` across Web (`apps/web`) and native
clients (`apps/native` on macOS, iOS, and Android via `nsgo`).

For frontend routes, shadcn CLI workflows, and lint guards, see
[apps/web/AGENTS.md](apps/web/AGENTS.md). For native shell contracts, see
[docs/dev/native-client.md](docs/dev/native-client.md). For the interactive
reference prototype, open [docs/design/prototype.html](docs/design/prototype.html).

## 1. Information architecture

`dex` uses a **Bot-First, Board-Auxiliary** architecture with full parity
between Desktop and Mobile.

- **Primary workspace — Bots**: Each Bot is an autonomous workspace with its
  own identity (`BotAvatar`), Main view (`/b/$botId`), Session tree
  (`/b/$botId/s/$sessionId`), Automations, and settings.
- **Auxiliary control tower — Board**: `/board` aggregates cross-bot state into
  four lanes: **Needs Decision**, **Running**, **Scheduled**, and **Done**.
  Selecting any Board card opens the owning Bot session. Approving or rejecting
  an action updates both the session and the Board.
- **Progressive disclosure**: Keep the main pane calm. Hide secondary context
  (Bot metadata, raw tool traces, full diffs) in an on-demand Inspector drawer
  on Desktop or an Adaptive Bottom Sheet on Mobile.

## 2. Aesthetic direction: Teapot Precision

`dex` uses a warm, utilitarian aesthetic inspired by precision instruments:
warm ceramic taupe surfaces, crisp `1px` structural borders, high-contrast ink
typography, and a single kiln-terracotta accent reserved for human decisions
and primary actions.

### Core rules (Do / Don't)

- **Do** separate hierarchy with three surface tiers (`canvas`, `surface`,
  `elevated`) and `1px` subtle borders. Reserve shadows for floating overlays
  (Command Palette, Quick Ask, Bottom Sheet, Popover).
- **Do** keep one primary focal anchor per screen. Use the terracotta accent
  only for primary actions and human-in-the-loop approvals.
- **Do** collapse completed tool calls into single-line capsules and promote
  only human-approval steps into bordered cards.
- **Don't** nest cards inside cards, add decorative gradients, or introduce
  arbitrary pixel sizes (`text-[13px]`) or palette colors (`bg-blue-500`).
- **Don't** treat Mobile as a shrunk Desktop sidebar. Give Mobile native
  thumb-first navigation with full Bot, Session, Board, and Routine parity.

## 3. Color and surface tokens

Update `apps/web/theme/dex-teapot.json` and `apps/web/src/styles.css` as the
canonical Web tokens, and mirror the same semantic palette in `apps/native`
(`nsgo/ui` surfaces such as tray menus and Quick Ask) so native chrome and the
embedded WebView match in both Light and Dark modes.

| Semantic token | Light (`Porcelain & Taupe`) | Dark (`Cast Iron`) | Role |
| :--- | :--- | :--- | :--- |
| `canvas` / `sidebar` | `#F5F3EF` (`oklch(0.963 0.007 80)`) | `#141311` (`oklch(0.185 0.005 75)`) | App canvas, sidebar, Board lane background |
| `surface` / `background` | `#FCFBFA` (`oklch(0.988 0.003 80)`) | `#1B1917` (`oklch(0.215 0.006 75)`) | `MainPane`, mobile header and bottom bar |
| `elevated` / `card` | `#FFFFFF` (`oklch(1 0 0)`) | `#23201D` (`oklch(0.248 0.007 75)`) | Board cards, approval cards, sheets, Quick Ask |
| `subtle` / `secondary` | `#ECE8E1` (`oklch(0.930 0.010 80)`) | `#282420` (`oklch(0.268 0.008 75)`) | Secondary pills, user message bubbles |
| `foreground` | `#1C1917` (`oklch(0.215 0.006 75)`) | `#F3EFEA` (`oklch(0.952 0.007 80)`) | Primary ink text |
| `muted-foreground` | `#8C857D` (`oklch(0.618 0.014 75)`) | `#7C756D` (`oklch(0.565 0.014 75)`) | Secondary metadata and timestamps |
| `primary` (accent) | `#B8502B` (`oklch(0.545 0.145 36)`) | `#E06D44` (`oklch(0.675 0.148 36)`) | Primary actions and human approval focus |
| `status-running` | `#B47218` | `#E5A93C` | Active tool execution pulse |
| `status-ok` | `#2D6A4F` | `#52B788` | Completed quietly / healthy local host |
| `destructive` | `#B9382C` | `#E05A4E` | Destructive actions and errors |

All text and interactive controls must meet WCAG AA contrast (`>= 4.5:1` for
body text, `>= 3:1` for large text and UI boundaries).

## 4. Typography and density

- **Dual-track typography**:
  - Use the native platform sans-serif stack (`SF Pro` on macOS/iOS, `Roboto`
    on Android, clean sans on Web) for prose, navigation, and headings.
  - Use local `JetBrains Mono` strictly for commands, tool names, logs, code,
    shortcuts, host status, and timestamps.
  - Apply `font-variant-numeric: tabular-nums` to all counts, durations, and
    timestamps.
- **Scale and alignment**: Use stock Tailwind font-size and radius tokens only.
  Tighten display/page headings slightly (`tracking-tight`).
- **Platform density**:
  - **Desktop**: Compact tool density (`32px` nav rows, `28px` secondary
    buttons, crisp `1px` dividers).
  - **Mobile**: Touch-first ergonomics (`>= 44×44px` tap targets for primary
    actions, approval buttons, and bottom tab items).

## 5. Agent-native interaction patterns

### Message and tool-call narrative

- **Running**: Single-line capsule with a subtle amber pulse dot and tool name.
- **Done**: Auto-collapsed single-line capsule (`✓ tool.name · summary · 1.4s`).
  Clicking expands inline on Desktop or opens a Bottom Sheet on Mobile.
- **Human-in-the-loop approval**: The only bordered, accent-highlighted card in
  the conversation stream. Show the exact command or impact clearly with one
  primary **Approve** button and one quiet **Reject** action.

### Cross-platform shell parity

- **macOS (`dex-native-titlebar`)**: Clear window traffic lights in the merged
  header, enable drag only on non-interactive chrome via `titleBarDragProps()`,
  disable text selection on chrome, and dim sidebar/header opacity when the
  window loses focus.
- **iOS / Android (`dex-mobile`, `DexMobileTabs/1`)**:
  - Provide a native bottom tab bar (`Bots`, `Board`, `Routines/Settings`) and
    a top Bot header that opens a Bot & Session Switcher Bottom Sheet.
  - Render Board lanes as segmented lane pills on Mobile instead of cramped
    horizontal columns.
  - Convert Desktop Dialogs/Popovers into drag-to-dismiss Bottom Sheets on
    Mobile, respecting `safe-area-inset-*` and soft keyboard height.
- **Quick Ask (`nsgo/ui`)**: Instant global overlay for dispatching a short
  task to a chosen Bot and handing off to the main window in one click.

## 6. Motion and verification

- Motion must communicate spatial continuity or state change only. Avoid
  decorative entrance animations. Respect `prefers-reduced-motion`.
- Every visual change must pass `mise run check:web` and visual review with
  `mise run dev:screenshots -- <out-dir> [<before-dir>]` across Light/Dark and
  Desktop/Mobile viewports, checking empty states, long CJK/English wrapping,
  tool expansion, and keyboard focus rings.
