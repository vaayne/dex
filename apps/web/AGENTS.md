# Web UI

## Development

Follow [Development](../../docs/dev/development.md) to run the server and the
Web UI. The server and the native app embed `dist/`; Git does not track it.
`public/assets` points to `apps/assets/`. Keep only public files there.

[OpenAPI](../../api/openapi.yaml) owns the HTTP contract. After a contract
change, run `mise run generate api`. Do not edit `src/api/generated/`.
Run `mise run check web` for types, lint, format, and Web tests.

## Routes and state

`src/main.tsx` registers routes. `src/routes/` contains page components.

- `/` opens `/bots` when the native mobile host sends `DexMobileTabs/1`.
  Otherwise it opens `/b/default`. `/bots` lists Bots. `/b/$botId` opens Main.
  `/b/$botId/s/$sessionId` opens a Session. Global Automations live at
  `/automations` (with optional `?bot=$botId` filter); `/b/$botId/automations`
  redirects to `/automations?bot=$botId`, and `/b/$botId/automations/$automationId`
  opens one Automation's detail page. Bot rows in the sidebar link to Main
  (`/b/$botId`) with `[BotAvatar] [name] [status dot]` only; the header
  `[Bot ▾]` dropdown links to Main chat, Bot settings (`/b/$botId/bot`),
  Automations (`/automations?bot=$botId`), and All sessions
  (`/sessions?bot=$botId`).
  **All sessions** opens `/sessions` with all Bots.
  The `bot` and `q` search parameters select a Bot and search text.
  `/b/$botId/sessions` redirects to `/sessions?bot=$botId`. Bot settings link to `/integrations`, `/channels`, and
  `/secrets` under the same path. The `/skills` redirect opens the Skills
  section of Bot Integrations. Bot Integrations also selects the plugin tools
  of the Bot.
- `/board` and `/board/$taskKey` show the
  [Board and Task views](../../docs/dev/tasks.md#board). Automation run updates
  link directly to `/b/$botId/s/$sessionId`.
- `/artifacts` lists published Artifacts across Bots. `artifact`, `version`, `bot`, and
  `session` link to a selection; a source Session selects its latest matching
  Version when no Version is explicit. `/b/$botId/artifacts` redirects here
  with its query string. Open in new tab links to the pinned Version URL.
- `/integrations` opens the MCP servers directory by default. `section`
  selects `skills` or `mcp`. `add=skill` selects Skills and focuses search.
  `add=mcp` selects MCP servers and opens the Add MCP server dialog. A change
  of directory clears `add` and keeps `target`. `target` preselects a Bot.
  An invalid target blocks submission.
- On hosts with `DexMobileTabs/1`, `/settings` shows the Settings index.
  On other hosts, it opens `/settings/general`. Settings pages use
  `/providers`, `/runners`, `/secrets`, `/plugins`, and `/about`
  under `/settings`. Web shows Settings navigation beside the page at `md`
  and above, and above the page in narrower windows.

Server settings and Automation result state stay on the server. `localStorage`
keeps theme, chat reading width (`dex-chat-width`, toggled in the Desktop chat
header and in Settings → General), sidebar choices,
and visits (`dex-recent-sessions`). `src/lib/app-state.tsx` keeps unsaved Bot
instructions in memory by Bot ID. A full reload discards them.
`src/lib/session-draft.ts` uses `sessionStorage` for a one-time composer draft
handoff. It also holds pending native shares for the matching Main composer
in memory. Shared files do not go into session storage.
`src/lib/bot.ts` serializes saves and fetches the saved Bot before
each write, so one save does not overwrite another field with stale data.

`src/lib/session-stream.ts` consumes the engine's transcript projection.
The shared transcript renders native and CLI actions, thoughts, and child cards
in order using the `src/components/ui/collapsible.tsx` and
`src/components/ui/trace.tsx` primitives. While a turn is running, steps render
as a flat timeline without an outer summary wrapper, collapsing only consecutive
read-only exploration runs (`>= 2` non-error read/search/list steps) into one
`Exploring …` / `Explored …` row. An active thought with text auto-expands while
streaming and auto-collapses once thinking finishes unless the Owner toggled it;
failed tool steps auto-expand with destructive styling so diagnostics are visible
immediately; normal tool steps stay closed until opened to load full data.
`Transcript` lifts disclosure choices and thought durations so manual expansions
survive the transition into a single-layer historical `TurnFold` once a non-empty
final answer starts (keeping `ChildCard`, `TaskCard`, and `VersionCard` outside
disclosures).
Main can keep its composer mounted while hidden. Browser tests must skip
`[inert]` subtrees. All Sessions share the three-layer composer:
Layer 1 above the card holds alerts, the collapsible Monitors strip, and
exclusive focus cards (hiding the composer until the Owner chooses to message
the Bot instead); Layer 2 holds `+` attachments, the borderless model and
thinking picker (which closes on model save and stays open on thinking changes),
and the four-state primary action slot with `Enter` / `Cmd+Enter` mode toggle;
Layer 3 below the card holds the single Location trigger, ACP mode, and the
Context ring. Clicking Location opens an `AdaptiveOverlay` (Dialog on desktop,
Drawer on narrow screens) with Runner (using `runnerEditable`, not transcript
content) and an inline project browser that does not send the composer draft.
Session Monitors are separate from header Activity and render as a collapsible
strip in Layer 1 for all Sessions, aggregating the
Session's monitors with direct active sub-sessions from `boardAttentionOptions`
and staying hidden when there are no monitors, active sub-sessions, or query
errors. The list query runs only while the Session is visible and ready, and
invalidates when `boardAttention` reports a change in the current Session's
`activeMonitors`. A local 1s timer updates live elapsed durations and
countdowns only while active work or scheduled waits are present. Process
monitors display only explicit labels (never command fallback text). Command
detail uses local state (`no-store`), not the query cache, and polls running
processes every 2.5s for live Vault-masked output tails. `src/lib/attachments.ts` uploads files as the Owner adds
them; a message contains only upload IDs. The [session contract](../../docs/dev/sessions.md)
owns Stop, fork, and result behavior. [Execution](../../docs/dev/execution.md)
owns the event and history format. Activity and All sessions check the clock every
15 seconds. Only a running Session can display **Stalled**. Use the deadline
from the [Session activity contract](../../docs/dev/sessions.md#activity-entry).

Shell opens one control stream with `src/lib/change-stream.ts`. Topics
invalidate Bot, Session, Board, Automation, and Artifact queries. Each
connection refreshes all covered queries. Task edits keep
the revision from edit start; a conflict asks the Owner to load current
values. Approval uses the current review sequence. Board sends Task messages
to `responsibleSessionId`, never to Main. Stop and resume are explicit Task
actions. Notes do not start work.

Settings → Plugins manages JS packages and their Sources through
`/api/settings/plugins`. The old `/settings/integrations` link opens it. Automation history and
Board share result actions in
`src/lib/automation-results.ts`. See the [Automation result contract](../../docs/dev/automations.md#results).

The About page calls `/api/system/*`. During a restart or upgrade, it polls
status. A changed `startedAt` confirms the restart. The native app exposes
workspace switching through `dex-workspace://settings`; `DexWorkspace/1` in
the user agent controls display. The link opens the connection screen and
does not select a server or clear a login.

Before React renders, `src/main.tsx` sets root `data-host` to `macos`, `ios`,
`android`, or `web` from the existing user agent tokens. Keep the `dex-native`
and `dex-mobile` classes and their Shell styles in `src/styles.css`. The ready
bridge sets macOS key-window focus and mobile geometry. Do not use the geometry
variables to reserve space the host already owns.

`src/lib/native-host.ts` owns access to `dexHost`. Check `DexPlatform` tokens
for platform UI. Gate Finder and Quick Look on macOS and a local workspace.
Send haptics only on native iOS and Android. Do not use `dexLocal` for OS services.

Shell sends native readiness after it installs event listeners and loads the
Bot list. It sends `commands: true`, `chrome: isNativeMac()`, and
`mobileTabs: supportsNativeMobileTabs()` with `op: "ready"`. It sends readiness again
when Android supplies a page token. It clears readiness and native shortcut
and tab ownership on unmount.

Keep Web navigation until `dex-native-mobile-tabs` confirms tab ownership.
Then hide the drawer and the header on top-level tab pages. The Settings
index shows the workspace switcher and appearance controls. The Shell sends
`mobileNav` with the selected `tab`, `canGoBack`, and `hideTabBar`. Hide the
tab bar on detail pages and when an overlay is open. After the handshake,
Settings sub-pages hide the Settings navigation and the tab bar. Use
`mobileParentRoute` for the visible Back link and for Android Back. Both
return from a Settings sub-page to `/settings`. Register new dialogs outside
the Shell with `useNativeBackOverlay`. The top dialog takes Back until it
closes, even while it saves.

On macOS, `dex-native-titlebar` controls the 48px merged header, the inset for
window controls, and the sidebar material. Set the local inset before first
paint. On a remote origin, wait for `merged: true`. Use `titleBarDragProps()`
on the header only. It sends mouse-down requests for drag or double-click.
Exclude controls and React portals. Keep the main pane and narrow drawer
opaque. See the [Native Client](../../docs/dev/native-client.md) for AppKit
behavior and fallback.

The application menu sends `dex-native-command` for Settings, Board, Search, and Toggle
Sidebar. Use the drawer below `lg` and the desktop sidebar at or above `lg`.
The sidebar lists four global views (Board, Automations, Artifacts, Integrations)
and minimal Bot rows (`[BotAvatar] [name] [status dot]`) above Settings.
`FullShell` always renders the compact top-bar status pill (`Activity`) at the
far right across all viewports. The Bot header renders a `[Bot ▾]` dropdown on
Main Chat, child Sessions, and Bot sub-pages. On Chat routes, the right side
renders New isolated session (`SquarePen`), Session artifacts (`FolderOpen`,
always visible, showing the count only when `> 0`, querying
`includeDescendants=true`), and Wide reading width (`Maximize2`/`Minimize2`,
Desktop only) before a vertical divider and the Sessions status pill.
The status pill opens a `360px` popover at `sm` or larger and a bottom sheet below `sm`.
`src/lib/session-seen.ts` marks an open Session seen without changing its last activity.
Sign-in and the embedded pane do not render Web Activity. Legacy native tabs
keep hiding top-level Web headers. `/sessions` is a detail page in that mode.
Web leaves `Cmd+K` to the native menu only after `dex-native-command-host`.
`Ctrl+K` stays in Web. Do not add menu routes to the external deep-link
allowlist. Current native hosts ignore `badge`, `status`, and `notify` with
`kind: "ask"`. The full Shell still sends these messages for older hosts.
`useSessionStream` sends new notices from mounted sessions for `notify_user`.
Do not notify for initial data. See the
[Native Client](../../docs/dev/native-client.md) for the full contract.

### Embedded pane contract

This contract applies when the host adds `DexEmbedded/1` alongside
`DexWorkspace/1` and `DexPlatform/<os>`. Keep the standalone Shell unchanged.

- `EmbeddedShell` keeps the change stream, Bot context, appearance sync,
  chat reading width sync (`dex-native-chat-width` / `chatWidth`), native app
  info and update checks (`dex-native-app-info` / `checkAppUpdates`),
  `dexHost` handshake, MCP OAuth, and the file picker. It does not mount the
  sidebar, drawer, mobile tabs, title bar, or search dialog. Embedded Settings
  pages show the Settings navigation bar, Appearance, and Workspace row across
  macOS, iOS, and Android. The native store drives badge and status updates.
- `BotLayout` keeps `BotPane` and `MainTimeline`. Hide the Bot title bar in the
  canvas. Report the current Web route with `embeddedRoute` and the loaded
  child session title with `embeddedTitle`. Report open dialogs with
  `embeddedOverlay`. Close the top Web overlay on `dex-native-back`.
- Hand off only `/bots`, `/settings`, `/sessions`, and `/b/$botId/sessions` with
  `openNativeRoute`. Keep Chat, Board, task details, Integrations, and
  configuration routes in the same canvas. Keep Web route query parameters.
- Apply `dex-native-share` to the Main draft for its `botId`. Use the route
  Bot or `default` if the message has no Bot ID. Send `saveArtifact` with
  the Artifact ID and Version for `/api/artifacts/{id}/versions/{n}` links in
  embedded Markdown, and the Bot ID and file name for legacy
  `/api/bots/{botId}/artifacts/{name}` links. See the
  [native route boundaries](../../docs/dev/native-client.md#native-first-boundaries).

### Artifact preview

Chat uses fixed Version metadata before previewing HTML, with a 512 KiB cap.
Do not mount previews in hidden Main or Board cards. The
Session artifacts popover lists Artifacts from the current Session and its
descendant child Sessions (`includeDescendants=true`), and shows an empty state
at 0 Artifacts.

Web renders the fixed Version URL in an opaque `sandbox="allow-scripts"`
iframe. The response keeps the baseline CSP and `nosniff` headers. The Web
new-tab action opens that URL. Neither action promises offline operation.
Native uses only the advertised capability: a sandboxed Apple data frame,
a separate native viewer, or Source and Save on iOS 17.0–18.3. Keep the
information popover accurate for the current host.

Source and Apple data frames use bounded reads (512 KiB in Chat, 5 MiB in
larger previews). Source shows the original text, not parsed HTML.
See the [Artifact contract](../../docs/dev/files.md#artifacts-and-file-delivery).

## Components and theme

Use [DESIGN.md](../../DESIGN.md) and the
[dex-design](../../.agents/skills/dex-design/SKILL.md) skill for visual
direction and review criteria; [docs/design/prototype.html](../../docs/design/prototype.html)
is an in-memory, reference-only proposal. The routes, host handshakes, and
component contracts in this file remain authoritative. Follow the
[cross-platform UI parity rule](../../.agents/rules/implementation.md#rules)
to keep Web and native clients in sync.

Compose the stock shadcn components in `src/components/ui/` (including
`collapsible.tsx` and `trace.tsx`) in domain
components. Keep route logic outside `ui/`. Do not add new primitives,
direct icon packages, or token aliases. Place pages in `FramedPage` or
`MainPane` from `src/components/page.tsx`. Use the wrappers in
`src/components/dialog.tsx`, `confirm.tsx`, `shell.tsx`, and `icon-button.tsx`
for focus, Escape, and navigation behavior. Automation forms use `AdaptiveOverlay`:
Dialog on desktop, the stock Base UI Drawer on narrow screens. Choose the
presentation when the form opens. A pending save blocks all dismissal paths.
Use the stock Tailwind font size
and radius scale. Do not use arbitrary pixel sizes such as `text-[13px]`. Use semantic color
tokens only. Do not use palette colors such as `bg-blue-500` or raw colors
such as `text-[#fff]` outside `ui/`; `mise run check web` rejects them.

For a PR that changes how the UI looks, take screenshots on the base branch and
on the PR branch. Run `mise run dev:screenshots -- <out-dir> [<before-dir>]`.
The task seeds a faux server and writes six PNGs. With `<before-dir>`, it also
writes `compare-<name>.png` files. Use the [design capture matrix](../../docs/dev/teapot-precision.md#browser-capture)
for simulated native hosts. Attach the comparison images to the PR.

`BotAvatar` shows a mascot from `apps/assets/bots/` that the Bot ID selects.
The default Bot shows the teapot (`dex-avatar.png`). Read
`apps/assets/bots/README.md` before you add a mascot.

`src/styles.css` owns shared styles and imports generated semantic colors. Use
its tokens and the local JetBrains Mono font. `src/components/theme.tsx` applies the system
theme until the Owner chooses a theme. The ready native Shell also sends
`appearance` with the saved `light`, `dark`, or `system` choice. Send it again
when the choice changes or Android installs the page token.

Review `components.json` and the stock `b4XKfdbOnQ` (`base-luma`) preset before
updating the foundation. Use the official CLI from `apps/web/`:

```sh
bunx --bun shadcn@latest apply b4XKfdbOnQ -y
bunx --bun shadcn@latest add button badge switch toggle-group dialog popover command tooltip skeleton input textarea label -y
```

The apply step adds packages and rewrites `src/lib/utils.ts`, the `cn`
imports, and the fonts in `src/styles.css`. Revert those changes: restore
`package.json`, `bun.lock`, and `src/lib/utils.ts`, and remove the
`shadcn/tailwind.css` import. Keep the `anchor` prop of `PopoverContent` and
the `data-[selected=true]` styles in `command.tsx` (marked `dex:`). Put the `/* oxlint-disable */` header back
at the top of each `src/components/ui/` file, then run `bunx --no-install vp fmt`.
Keep the stock radius in `src/styles.css`. Do not copy preset colors into it.

Edit `theme/dex-teapot.json` to change shared colors. Run `mise run generate theme`
from the repository root and review the generated Web CSS and native sRGB tokens.
Run `mise run generate --check theme` to check both outputs without rewriting them.
Edit `src/lib/genui/catalog.ts` to change the Generative UI component catalog,
then run `mise run generate genui` to update `internal/session/genui_prompt_gen.txt`
and `mise run generate --check genui` to check for drift.
Run `mise run check web` for the import, token, color, and font size and radius guards.
