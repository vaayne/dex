# NSGo Hybrid UI Spike Report

**Branch:** `poc/nsgo-hybrid-spike`\
**NSGo version:** `v0.7.0`\
**Targets verified:** `web` (real headless Chromium 159), `macos_arm64` (native AppKit + WKWebView), and `ios_simulator` (iOS 26.5 Simulator + Liquid Glass `UITabBar` + WKWebView)

## Goal

Validate whether Dex can run a single cross-platform **NSGo shell + lightweight native workspace pages (`Board`, `Settings`)** across macOS and Web while keeping complex interactive views (**full Chat `<SessionPage />` with Composer, Model Picker, attachments, and interactive cards, plus `<TaskDetailPane embedded />`**) inside a single **keep-alive Web Surface**:

- **macOS (and future iOS/Android):** persistent `core.WebView` loading `transcript-embed.html` (hidden via `Display: core.DisplayNone` while viewing native pages, never destroyed)
- **Web (`GOOS=js GOARCH=wasm`):** persistent `core.Native` mounting an open **Shadow DOM** root directly in the same page DOM (**zero `<iframe>`**)

Both targets share a minimal JSON bridge (`navigate`, `theme(dark, chatWidth)` ↔ `ready`, `navigate`, `openExternal`, `shortcut`). Keeping the Composer and interactive cards inside `<SessionPage />` eliminates the heavy transcript/composer state synchronization that v1 required.

## What was built

- `apps/web/src/lib/portal-container.tsx` + 5 Base UI primitives (`popover.tsx`, `dialog.tsx`, `dropdown-menu.tsx`, `tooltip.tsx`, `drawer.tsx`)
  - Wires optional `PortalContainerContext` so `@base-ui/react` portals mount inside the ShadowRoot when embedded (normal Web mode passes `undefined` and keeps default `document.body` behavior).
  - `dropdown-menu.tsx` defaults `modal={false}` when `PortalContainerContext` is set so Base UI's full-viewport backdrop does not block clicks on the native NSGo sidebar.
- `apps/web/src/transcript-embed.tsx` + `transcript-embed.html` + `vite.transcript.config.ts`
  - Standalone Vite entry hosting full `<SessionPage />` and `<TaskDetailPane embedded />` with `QueryClientProvider`, `AppProvider`, `InPaneContext`, `ShellContext`, and memory-history TanStack Router without modifying `apps/web/src/main.tsx` or `apps/web/vite.config.ts`.
  - Intercepts host-owned paths (`/board`, `/settings`, `/b/*/bot`) before navigation so the active Chat session is never unmounted.
  - Inline `shadowDomCompatPlugin` extracts `@font-face` and `@property` rules into `transcript-document.css` and rewrites `:root` → `:host, :root` in `transcript-embed.css`.
- `experiments/nsgo-hybrid/`
  - `main.go`: enables `nsgo.WindowMaterial(core.WindowMaterialSidebar)` on macOS and lets `ui.SidebarShell` own its 48pt titlebar for aligned traffic lights.
  - `theme.go`: Dex Warm Editorial Atelier light/dark palette mirrored from `apps/native/internal/theme/tokens_gen.go`.
  - `dto.go` + `transcript_state.go` + `client*.go`: minimal DTOs, route parser/formatter (`/`, `/board`, `/settings`, `/tasks/<key>`, `/b/<botId>`, `/b/<botId>/s/<sid>`), and lean API client (dead Go-side SSE transcript reducer removed).
  - `transcript_host.go` + `transcript_native.go` (`core.WebView`) + `transcript_web.go` (`core.Native` Shadow DOM).
  - `board/board.go` (`core.Deferred{Chunk: "board"}`): native Board page opening `/tasks/<key>` inside the keep-alive Web Surface.
  - `settings/settings.go` (`core.Deferred{Chunk: "settings"}`): native Settings page syncing Light/Dark appearance and Centered (`760px`) / Wide (`1280px`) chat width live with the Web Surface.
  - `app.go`: desktop 3-column shell with transparent sibling right Sessions rail (`272pt`), elevated active navigation pills with terracotta left bar, `Search ⌘K` pill, native macOS application menu (with `Edit` copy/paste), `⌘K`/`⌘B`/`⌘⌥B`/`⌘,` shortcuts, and `DisplayNone` keep-alive mounting for the Web Surface. On mobile (`iOS`/`Android`), switches to native `ui.TabShell` (`Chat` / `Board` / `Settings` with SF Symbols), `ui.TabBarInset(cx)` bottom clearance, and a swipe-to-dismiss `ui.Sheet` Sessions/Bots drawer.
  - `preview/main.go`: local static + SSE reverse-proxy server with `.br`/`.gz` negotiation for `.wasm`.

## Measurements

### Bundle & binary sizes

| Artifact                                 |     Raw |                  Gzip |              Brotli | Notes                                                                                                    |
| ---------------------------------------- | ------: | --------------------: | ------------------: | -------------------------------------------------------------------------------------------------------- |
| NSGo Web `app.*.wasm`                    |   23 MB | 5.7 MB (`.wasm.gzip`) | 4.7 MB (`.wasm.br`) | Smaller than v1 (24.85 MB raw) after removing Go-side SSE/message reducer                                |
| `transcript-embed.js` (core)             | 1.30 MB |                413 KB |                   — | Full `<SessionPage />` + `<TaskDetailPane />` + Router + Query (Mermaid/KaTeX/Cytoscape/ELK lazy-loaded) |
| `transcript-embed.css` (Shadow DOM)      |  183 KB |                     — |                   — | Full Tailwind v4 + Dex styles scoped with `:host, :root`                                                 |
| `transcript-document.css` (doc `<head>`) |  9.8 KB |                     — |                   — | Hoisted `@font-face` + `@property` rules                                                                 |
| macOS `.app` (`macos_arm64`)             | 15.2 MB |                     — |                   — | Built in ~0.8–2.0s; zero custom ObjC/Swift                                                               |
| iOS `.app` (`ios_simulator`)             | 15.1 MB |                     — |                   — | Built in 5.2s; `MinimumOSVersion: "17.0"`, zero custom Swift/ObjC                                        |

### Cold load & runtime (localhost, headless Chromium 159)

- `nsgo:main-start`: **64–65 ms** (compile **13–15 ms**) via `DecompressionStream`.

## Verification results

1. **Static checks, lint, and unit tests**
   - `vp fmt`, `vp lint` (0 warnings, 0 errors), `tsc --noEmit` → PASS
   - `gofmt`, `golangci-lint run ./experiments/nsgo-hybrid/...` (0 issues), `go test ./experiments/nsgo-hybrid/...` → PASS (`TestParseAndFormatRoute`, `TestBoardGroupTasks`)
   - `go tool nsgo check -target macos_arm64,ios_simulator,web ./experiments/nsgo-hybrid` → PASS
   - `go tool nsgo build -target macos_arm64,web ./experiments/nsgo-hybrid` → PASS (4.6s)
   - `go tool nsgo build -target ios_simulator -sign=- -open=false ./experiments/nsgo-hybrid` → PASS (5.2s, 15.1 MB)
2. **Web E2E (disposable `dex-e2e` with `DEX_FAKE_MODEL=1`, `faux/echo`)**
   - `iframes: 0`, `hasShadowRoot: true`, `docCssLoaded: true`, `mountCount: 1`, `consoleErrors: []`, `pageErrors: []`.
   - Model Picker `Popover` and Task Detail Actions `DropdownMenu` both rendered **inside the ShadowRoot** (`leakedToBody: false`) with exact theme colors (`rgb(253, 253, 252)` light / `rgb(45, 43, 38)` dark).
   - Live message send/reply streaming via React Composer succeeded (`echo: Hello from NSGo hybrid v2!`).
   - Draft preservation across native routes: typed `"keep-alive draft test"` (unsent) → **Board** → **Settings** (Dark + Wide) → **Board** → **Task Detail (`/tasks/T-2`)** → **Chat (`/b/default`)** → `mountCount === 1`, `draftValue === "keep-alive draft test"`, `darkClass: true`, `chatWidth: "wide"`.
   - Screenshots visually confirmed symmetric left/right rail fills, 4-sided rounded inset card with shadow, zero stray borders on inactive rows, and `PanelRight` toggle hidden on Board/Settings.
3. **macOS native check**
   - Rebuilt `Dex Hybrid Spike.app` launched against `DEX_API_URL=http://127.0.0.1:19587`; logs confirmed `Go-http-client/1.1` API calls and `WKWebView` loading `SessionPage` assets, fonts, SSE `/events`, `/api/models`, and `/api/bots/default/runners`.
4. **iOS 26.5 Simulator check (`DexStitchIOS`)**
   - Installed and launched `io.recally.dex.hybridspike` with `SIMCTL_CHILD_DEX_API_URL=http://127.0.0.1:19587`; logs confirmed Go API/SSE calls and `WKWebView` loading `/transcript/transcript-embed.{html,js,css}`, fonts, `/events`, `/api/models`, and `/api/bots/default/runners` with zero ATS errors.
   - Screenshot verified the native iOS 26 Liquid Glass floating `UITabBar` (`Chat` / `Board` / `Settings`), safe-area header placement, `ui.TabBarInset(cx)` clearance above the tab bar, and seamless `#faf9f2` surface matching `<SessionPage />`.

## Real seams & friction found

1. **`ui.SidebarShell.Right` breaks macOS vibrancy symmetry**:
   - NSGo's built-in `Right` panel hardcodes `Background: Alpha(colors.Background(), 0.8)` and attaches flush to the center card with a hard 1px line.
   - Fix: rendered the right Sessions rail as a **sibling transparent `core.View`** outside `ui.SidebarShell`, moved the outer fill/vibrancy backdrop to `rootRow`, and placed `PanelRight` in `Actions` only on `routeChat`.
2. **Base UI `DropdownMenu` inside Shadow DOM**:
   - Default `modal` mode placed a full-viewport `role="presentation"` backdrop inside the ShadowRoot that blocked clicks on the native NSGo sidebar; mitigated with `modal={false}` when `PortalContainerContext` is active.
   - Known gap: `DropdownMenu` inside Shadow DOM did not close on `Escape` (clicking outside closes it; `Popover` closes on `Escape` normally).
3. **`core.Style` border defaults**:
   - Setting `BorderWidth: 1` with `BorderColor: 0` draws a visible outline using NSGo's default foreground border color. Inactive rows must set `BorderWidth: 0`.
4. **Shared Go packages & Wasm size**:
   - `internal/api` and `internal/engine` still pull in `modernc.org/sqlite`, `tailscale.com`, and `gvisor` under `js/wasm`; `apps/native/internal/theme` is package-scoped.
   - Web still ships a dual runtime (**4.7 MB br Wasm + 413 KB gzip React Web Surface**).

## Recommendation

Moving the **shell + lightweight workspace pages (`Board`, `Settings`) to NSGo** while keeping **full Chat + complex pages (`TaskDetail`) inside a single keep-alive Web Surface** is dramatically cleaner and lower-risk than splitting the Composer away from `<Transcript />`:

- Bridge surface shrinks to just `navigate` + `theme(dark, chatWidth)` + `shortcut`/`openExternal`.
- Visual parity on macOS now closely matches `main` thanks to `WindowMaterialSidebar` and the symmetric sibling right rail.
- Next evaluations before committing beyond spike: test `ios_simulator` and `android` builds (where NSGo's native navigation/gestures/sheets have the largest advantage over thin-shell WebView), measure 4G cold start on Web, and resolve `DropdownMenu` `Escape` handling inside Shadow DOM.
