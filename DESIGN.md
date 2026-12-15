# Dex Design System (`Teapot Precision`)

This document defines the visual direction, design roles, and cross-platform
review criteria for `dex` across Web (`apps/web`) and native clients
(`apps/native` on macOS, iOS, and Android via `nsgo`).

Shipped contracts remain authoritative:

- Routes, state, shadcn/Base UI foundation, and lint guards:
  [apps/web/AGENTS.md](apps/web/AGENTS.md)
- Native shell handshakes and mobile tabs (`DexMobileTabs/1`: Bots, Board,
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

## 2. Aesthetic direction: Teapot Precision

`dex` uses a warm, utilitarian aesthetic: warm ceramic taupe surfaces, crisp
`1px` structural borders, high-contrast ink typography, and a single
kiln-terracotta primary accent reserved for primary actions and human decisions.

### Core rules (Do / Don't)

- **Do** separate hierarchy with three conceptual surface roles mapped to
  shipped semantic tokens: **canvas** (`bg-sidebar`), **surface**
  (`bg-background`), and **elevated** (`bg-card` / `bg-popover`). Do not create
  literal `canvas` or `surface` token aliases in `apps/web`.
- **Do** keep one primary focal anchor per screen. Reserve `primary` for
  primary actions and human-in-the-loop approvals.
- **Do** show intermediate chat steps as closed, compact summaries from the
  start. Keep running and failure status visible without showing tool output.
  Promote only human-approval steps into bordered focal cards.
- **Don't** nest cards inside cards, add decorative gradients, or introduce
  arbitrary pixel sizes (`text-[13px]`) or palette colors (`bg-blue-500`).
- **Don't** lock iOS or Android tablets to a phone layout. Pick Mobile, Pad, or
  Desktop tiers from the available window size and keep touch-first ergonomics
  on touch devices.

## 3. Color and surface tokens

[`dex-teapot.json`](apps/web/theme/dex-teapot.json) owns shared semantic colors
and the two native-only primary fills. `mise run generate theme` produces
[Web CSS](apps/web/theme/tokens.gen.css) and the [native sRGB palette](apps/native/internal/theme/tokens_gen.go).
Web layout stays in `apps/web/src/styles.css`. Native chrome and widgets use the generated palette.

| Design role    | Shipped Web token     | Light (`Porcelain & Taupe`)         | Dark (`Cast Iron`)                 |
| :------------- | :-------------------- | :---------------------------------- | :--------------------------------- |
| Canvas         | `sidebar`             | `oklch(0.965 0.01 80)` (`#f5f2eb`)  | `oklch(0.19 0.008 75)` (`#161411`) |
| Surface        | `background`          | `oklch(0.985 0.006 85)` (`#fcfaf6`) | `oklch(0.21 0.008 75)` (`#1a1814`) |
| Elevated       | `card` / `popover`    | `oklch(1 0 0)` (`#ffffff`)          | `oklch(0.25 0.009 75)` (`#24211d`) |
| Subtle         | `secondary` / `muted` | `oklch(0.955 0.012 80)` (`#f2efe8`) | `oklch(0.29 0.01 75)` (`#2e2a25`)  |
| Primary ink    | `foreground`          | `oklch(0.28 0.012 70)` (`#2d2823`)  | `oklch(0.93 0.01 85)` (`#ebe7e0`)  |
| Metadata ink   | `muted-foreground`    | `oklch(0.52 0.015 75)` (`#6e6860`)  | `oklch(0.72 0.015 80)` (`#aaa49a`) |
| Primary accent | `primary`             | `oklch(0.515 0.145 36)` (`#aa4124`) | `oklch(0.72 0.138 36)` (`#ed8366`) |
| On-primary ink | `primary-foreground`  | `oklch(0.99 0.01 85)` (`#fffbf4`)   | `oklch(0.16 0.02 36)` (`#150a07`)  |
| Running / Warn | `--orange`            | `#b45309`                           | `#e0a25a`                          |
| Healthy / Done | `--green`             | `#2e7d32`                           | `#3fc07a`                          |
| Destructive    | `--red`               | `#c4242a`                           | `#e5566f`                          |

All text and interactive controls must meet WCAG AA contrast (`>= 4.5:1` for
body and metadata text, `>= 3:1` for large text and UI boundaries).

## 4. Typography and density

- **Dual-track typography**:
  - Use the native platform sans-serif stack (`SF Pro` on macOS/iOS, `Roboto`
    on Android, system sans on Web) for prose, navigation, and headings.
  - Use local `JetBrains Mono Variable` for commands, tool names, logs, code,
    shortcuts, host status, and timestamps.
  - Apply `tabular-nums` to counts, durations, and timestamps.
- **Scale and density**: Use stock Tailwind font-size and radius tokens only.
  Keep Desktop compact and ensure Mobile primary touch targets are `>= 44×44px`.

## 5. Cross-platform shell parity

The [native client contract](docs/dev/native-client.md#native-first-boundaries)
sets the order of the shell and workspace changes.

- **Unified responsive shell:** Web and native (`apps/native`) use the same
  three size tiers across macOS, iOS, iPadOS, and Android:
  - **Mobile** (`width < 640` or `height < 500`): full-width content with a
    top-left toggle that opens the left-edge sidebar drawer.
  - **Pad** (`640 <= width < 1024` and `height >= 500`): a docked 56pt/px icon
    rail on the left plus the same left-edge sidebar drawer.
  - **Desktop** (`width >= 1024` and `height >= 500`): a docked collapsible
    sidebar. On macOS, let NSGo own the title bar, menus, and window material.
    Keep the main pane and narrow drawer opaque.
- **Workspace:** Open the default Bot Main Chat directly. Keep one warm
  `DexEmbedded/1` canvas per workspace for Chat, Board, Task Detail,
  Integrations, and configuration, and keep it mounted across window resizes
  and orientation changes. Hide it only on the native Sessions page. Do not
  show a second sidebar, tab bar, or title bar. Keep Quick Ask on the native
  palette.

### Screen layout parity

- **Bot identity.** Web and native use the same mascot for each Bot ID. The
  default Bot uses the Dex teapot. Show the avatar beside Bot names in the
  sidebar, Bots list, Chat header, Board rows, and Task Detail.
- **Sidebar and drawer.** Put Search at the top of the sidebar above the four
  global views: Board, Automations (`/automations`, with `?bot=$botId` filter),
  Artifacts, and Integrations. Put Create Bot in the Bots section title. Keep
  Bot row positions fixed; provide `+` (New isolated session) and `⚙` (Bot
  settings) on row hover/selection (and at least 44px touch targets for the
  active Bot in mobile drawers). Below Bots and above Settings, show a
  collapsible **Sessions** section with an `All →` link to `/sessions`:
  `Needs you` (shown only when `> 0`, auto-expanded, including penetrated child
  sessions with waits, failures, stalls, or offline runners), `Running` (shown
  only when `> 0`, collapsed by default with count, covering running, queued,
  and active Monitors without duplicating Tasks and delivery Sessions), and
  `Recent` (always present, collapsed by default, with unread green dots,
  one-click mark-read, and local visits; keep a single `All →` entry in the
  `Sessions` header, align all session rows on one left edge without a leading
  status-icon column, use compact elapsed text without repeating `"Running"`,
  protect Bot names with `shrink-0` truncation priority, and disambiguate
  same-title Recent rows with `#id` across Web and Native). Persist expansion
  preferences in local storage. Anchor Settings and workspace switching in one
  compact footer row.
- **Top-bar live status pill.** Do not show a persistent pulse icon in the
  header when the desktop sidebar is expanded. When the sidebar is collapsed to
  a rail or hidden, or on narrow/mobile viewports, show one compact status pill
  with a count (`Needs you` → `Running` → `Unread` → `Idle`) at the far right
  of the header. It opens the same Live Sessions list as a popover on Desktop
  and Pad, and a bottom sheet on a phone. Native shells keep the header
  Activity control until the native sidebar adds the collapsible Sessions
  section.
- **Chat.** Use one left-aligned shell header with a clickable Bot name and a
  `Bot / Session` breadcrumb on child Sessions. Keep the right side of the
  header minimal for both Main and child Sessions: omit New isolated session,
  the Bot menu, and any persistent pulse icon when the desktop sidebar is
  expanded. Show the Session files (`FolderOpen` + count) button on demand only
  when the current Session or its descendant child Sessions (along `parent_id`,
  excluding independent isolated, Task delivery, and Automation Sessions) have
  published at least one Artifact; hide it completely at 0 files. Label files
  from descendant Sessions with their source Session title. Keep Wide reading
  width (`760px` vs `1280px`) in Global Settings → General under Appearance.
  Use the same three-layer composer for all writable Sessions, including Main.
  Layer 1 sits above the card and stays empty when idle; it holds alerts,
  notices, the collapsible single-row Monitors strip (aggregating this
  Session's monitors and direct active sub-sessions, hidden when there are no
  monitors, active sub-sessions, or errors), and exclusive focus cards for bot
  questions and CLI permissions with a toggle to reveal the composer and a Stop
  action when stoppable. Layer 2 is a single-bordered card with only `+`
  (attachments) and a borderless model and thinking button on the left, and a
  single primary action slot on the right (disabled send, terracotta send, ink
  stop when running with no draft, or a terracotta split button for `Steer` /
  `Queue` and `Stop` when running with a draft). Layer 3 is a 24px borderless
  footer below the card with one Location trigger on the left (opening an
  `AdaptiveOverlay` for Runner and inline project browsing) and ACP mode plus a
  16px Context ring on the right. Show active sub-sessions and active
  reminders, checks, and processes before at most three recent completions in
  Monitors, and keep Outbox out of this strip. Use tiered collapsed cues
  (red error, warm orange for needs-attention sub-sessions or unknown state,
  terracotta pulse with live `tabular-nums` elapsed time for running processes
  and sub-sessions, quiet clock with countdown for scheduled waits, and muted
  collapse once all work ends) while showing explicit process labels and
  on-demand live masked output tails in expanded command details. Keep approvals,
  blocking errors, and their corrective actions visible. Make each primary
  touch target at least 44px wide and 44px high. Center Jump to latest on the
  transcript reading column above the composer. Use the same Web transcript and
  composer in the browser and the canvas.
- **Artifacts.** Put the global `/artifacts` directory between Automations and
  Integrations. Use a collapsible list beside the preview on desktop and
  list-to-detail navigation with a Back control on phones. Keep standard
  Dex controls for file search, Bot and type filters, and Version selection.
  Primary phone actions use 44px touch targets. The Chat files popover lists
  Artifacts from the current Session and its descendant child Sessions along
  `parent_id`, with source Session labels for child files. Keep the preview stage clean: use the
  information popover to explain script execution and the platform's
  isolation limits. Keep Source available without running scripts. See
  [the Artifact contract](docs/dev/files.md#artifacts-and-file-delivery).
- **Settings.** Keep Global Settings focused on five system areas (`General`,
  `Providers`, `Runners`, `Secrets`, and `About`). On every platform (Web,
  macOS, iOS, iPadOS, and Android), open Settings directly at General with
  Settings sub-navigation beside the page at `md` and above (or above the page
  when narrower), Appearance, a compact native Workspace row when embedded, Bot
  defaults, and Archived bots. `Secrets` manages the shared Vault and
  1Password.
- **Integrations.** Put `MCP servers`, `Skills`, and `Plugins` in the top-level
  `Integrations` directory so all capability extensions live in one place.
- **Bot Profile.** Render Bot settings (`/b/$botId/bot`) as a single-column
  profile page with no top sub-navigation bar: Profile & Model, Instructions,
  inline Channels (drilling into per-channel setup), Capabilities rows
  (drilling into Bot Integrations and Bot Secrets, which stay inside the Bot
  and show inherited shared entries alongside Bot overrides), and Archive.
  Show clickable `Bot / Settings / Page` breadcrumbs on both Web and native
  shells.
- **Board.** Use a wide page (`max-w-[1120px]`) with one quick-add bar and a
  3-layer "ball in whose court" layout:
  1. Full-width **Needs you** at the top (the single `primary` focal anchor,
     hidden when empty): owns every `in_review` task (owner-reviewed tasks keep
     inline `Approve` actions; non-owner `in_review` tasks show a one-click
     inspection row), open `needs_attention` tasks, `ask_user` questions, CLI
     permission prompts, unconfigured Automations, and held events, with an
     accurate non-duplicated count.
  2. Spacious 2-column open work below (**In Progress** on the left for active
     `in_progress` tasks; **Up Next** on the right merging `ready` ahead of
     `backlog` with a light `Backlog` divider). Hide empty columns so a single
     active column fills the width and two columns share a 50/50 split. Do not
     render a standalone `Blocked` strip; pin `blocked` and `stopped` tasks to
     the top of their own column with an urgent status badge. Use scannable task
     cards (key, relative update time, title, optional one-line goal preview,
     assignee avatar and name, and status badge).
  3. **Updates** (when present) and **Completed** (`done` and `cancelled`,
     collapsed by default using compact single-line rows) at the bottom.
- **Task Detail.** Place a compact Status & Action Bar at the top (Status,
  Assignee Bot, Reviewer, work state, Blocked badge, Delivery session,
  Stop/Resume delivery, Updated time, short attention/next-check facts, and
  Subtask/Dependency triggers). Place Review and Blocker banners at the top of
  the main column, followed by a standalone Brief card (Result, Goal,
  Acceptance criteria) that collapses long briefs by default with an explicit
  toggle, and a unified Activity Stream (pinned Composer above a newest-first
  Timeline, demoting Composer submit when Review approval is primary). When
  context exists (parent, subtasks, dependencies, sessions, links, or
  deliverables), use a wide page with a `20rem` right context rail at `xl` and
  above; otherwise keep the default single-column width.

## 6. Motion and verification

- Motion must communicate spatial continuity or state change only. Avoid
  decorative entrance animations. Respect `prefers-reduced-motion`.
- Run `mise run check web` for every Web change.
- Run `mise run dev:screenshots -- <out-dir> [<before-dir>]` for Web
  before/after visual diffs (it captures six Web views, including one 390px
  light viewport, without native UA or focus simulation). For Dark mode and
  native shells, use the [design capture matrix](docs/dev/teapot-precision.md#browser-capture).
  Also run targeted native-host and keyboard checks when those behaviors change.
