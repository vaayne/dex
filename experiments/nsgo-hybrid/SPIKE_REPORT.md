# NSGo Hybrid UI Spike Report

**Branch:** `poc/nsgo-hybrid-spike`\
**NSGo version:** `v0.7.0`\
**Targets verified:** `web` (real headless Chromium 159) and `macos_arm64` (native AppKit + WKWebView)

## Goal

Validate whether Dex can move most UI chrome and workspace pages (Sidebar, Header, Composer, Command Palette, Board) into a single cross-platform NSGo codebase while keeping **only Chat Transcript** rendered by the existing React `<Transcript />` component:

- **macOS (and future iOS/Android):** `core.WebView` loading `transcript-embed.html`
- **Web (`GOOS=js GOARCH=wasm`):** `core.Native` mounting an open **Shadow DOM** root directly in the same page DOM (**zero `<iframe>`**)

Both targets share the exact same JSON host/transcript message protocol (`frame`, `theme`, `scrollToBottom` ↔ `ready`, `navigate`, `openExternal`, `shortcut`, `retry`).

## What was built

- `apps/web/src/transcript-embed.tsx` + `transcript-embed.html` + `vite.transcript.config.ts`
  - Standalone Vite entry that wraps the real `apps/web/src/components/bot/transcript.tsx` with `QueryClientProvider` and a memory-history TanStack Router without touching `apps/web/src/main.tsx` or `apps/web/vite.config.ts`.
  - Inline `shadowDomCompatPlugin` extracts `@font-face` and `@property` rules into `transcript-document.css` (browsers ignore those rules inside Shadow DOM) and rewrites `:root` → `:host, :root` in `transcript-embed.css` so Tailwind v4 + Dex tokens resolve cleanly inside both ShadowRoot and standalone HTML.
- `experiments/nsgo-hybrid/`
  - `theme.go`: Dex Warm Editorial Atelier light/dark palette mirrored from `apps/native/internal/theme/tokens_gen.go`.
  - `dto.go` + `transcript_state.go` + `client*.go`: Minimal DTOs, SSE reducer (`snapshot`/`run`/`item`/`append`), `net/http` SSE on native, and native browser `EventSource` on Web.
  - `transcript_host.go` + `transcript_native.go` (`core.WebView`) + `transcript_web.go` (`core.Native` Shadow DOM).
  - `board/board.go`: Separate package mounted via `core.Deferred{Chunk: "board", ...}`.
  - `app.go`: `ui.SidebarShell` (`SidebarShellInset`), live Bot list, session switcher, native `ui.Input` Composer with per-session drafts, `ui.CommandDialog` (`⌘K`), `⌘B` sidebar toggle, `Escape` close/abort, light/dark toggle, and `cx.AppURL()` / `cx.OnAppURLChange` browser history sync.
  - `preview/main.go`: Local static + SSE reverse-proxy server with `.br`/`.gz` negotiation for `.wasm`.

## Measurements

### Bundle & binary sizes

| Artifact                                      |      Raw |                   Gzip |              Brotli | Notes                                                                                                                     |
| --------------------------------------------- | -------: | ---------------------: | ------------------: | ------------------------------------------------------------------------------------------------------------------------- |
| NSGo Web `app.*.wasm`                         | 24.85 MB | 6.12 MB (`.wasm.gzip`) | 4.8 MB (`.wasm.br`) | `wasm.split: always` with explicit `board` chunk did **not** emit a separate chunk (shared `core`/`ui` runtime dominates) |
| `nsgo.*.js` + `wasm_exec.*.js` + `page.*.css` |   ~55 KB |                      — |                   — | NSGo web loader & runtime                                                                                                 |
| `transcript-embed.js` (core)                  |  1.02 MB |                 323 KB |                   — | React + `<Transcript />` + Router + Query (Mermaid/KaTeX/Cytoscape/ELK are separate lazy chunks)                          |
| `transcript-embed.css` (Shadow DOM)           |   187 KB |                  30 KB |                   — | Full Tailwind v4 + Dex styles scoped with `:host, :root`                                                                  |
| `transcript-document.css` (doc `<head>`)      |    10 KB |                 1.5 KB |                   — | Hoisted `@font-face` + `@property` rules                                                                                  |
| `geist-latin-wght-normal.woff2`               |  29.4 KB |                      — |                   — | Loaded inside doc head, applied seamlessly in Shadow DOM                                                                  |
| macOS `.app` (`macos_arm64`)                  |  15.3 MB |                      — |                   — | Built in 6.7s; zero custom ObjC/Swift                                                                                     |

### Cold load & runtime (localhost, headless Chromium 159)

- Browser fetched `/app.*.wasm.gzip` (6.12 MB via NSGo's `DecompressionStream`)
- `nsgo:wasm-fetch-start`: **15 ms**
- `nsgo:wasm-response-end`: **39 ms**
- `nsgo:wasm-compile-end` / `nsgo:main-start`: **54 ms** (compile **14 ms**; prior run **6 ms**)
- Note: On slow/mobile networks, downloading **6.12 MB gzip** (or **4.8 MB Brotli** with server negotiation) **plus** **323 KB gzip** React Transcript JS is the primary Web trade-off compared to a pure React SPA.

## Verification results

1. **Unit tests & cross-target checks**
   - `go test -v ./experiments/nsgo-hybrid/...` → PASS (`TestParseAndFormatRoute`, `TestTranscriptStateReducer`, `TestBoardGroupTasks`)
   - `go tool nsgo check -target macos_arm64,web ./experiments/nsgo-hybrid` → PASS
   - `go tool nsgo build -target macos_arm64,web ./experiments/nsgo-hybrid` → PASS (11.5s total)
2. **Web E2E (disposable `dex-e2e` with `DEX_FAKE_MODEL=1`, `faux/echo`)**
   - Zero `<iframe>` elements; open Shadow DOM root confirmed (`hasShadowRoot: true`, `docCssLoaded: true`).
   - Exact Dex tokens resolved inside Shadow DOM:
     - Light: `rgb(250, 249, 242)` bg (`#faf9f2`), `rgb(59, 53, 43)` text (`#3b352b`), `"Geist Variable"`.
     - Dark: `rgb(36, 35, 31)` bg (`#24231f`), `rgb(232, 226, 217)` text (`#e8e2d9`).
   - Native Composer send → live streaming reply rendered inside React `<Transcript />` (`"Hello from NSGo hybrid spike"` → `"echo: Hello from NSGo hybrid spike"`).
   - Theme toggle updated NSGo shell and Shadow DOM `.dex-transcript-root.dark` together.
   - Shortcut forwarding from focused Transcript Shadow DOM: `Meta+k` opened NSGo `command-dialog`, `Escape` closed it.
   - Sidebar `Board` → URL `/board` rendered seeded tasks (`T-1`, `T-2`); clicking a task navigated to `/b/default`; browser `goBack()` returned to `/board`.
   - `consoleErrors: []`, `pageErrors: []`.
3. **macOS native smoke check**
   - `Dex Hybrid Spike.app` stayed alive cleanly against `DEX_API_URL=http://127.0.0.1:19587`.
   - Preview logs confirmed Go backend client (`Go-http-client/1.1`) opened `/api/events/stream`, fetched `/api/bots`, `/api/tasks`, `/api/board/attention`, `/api/bots/default/sessions/main`, `/api/bots/default/sessions`, and streamed `/api/bots/default/sessions/1/events`.
   - `WKWebView` loaded `/transcript/transcript-embed.html`, `transcript-embed.js`, `transcript-embed.css`, and `geist-latin-wght-normal-*.woff2`.

## Real seams & friction found

1. **`internal/api` and `internal/engine` cannot be imported from Wasm**:
   - Under `GOOS=js GOARCH=wasm`, `internal/api` and `internal/engine` pull in **1,052 transitive packages**, including `tailscale.com`, `gvisor`, and `modernc.org/sqlite` (which fails to compile on `js/wasm`).
   - Fix: extract lightweight shared API DTO types into a pure-Go package (e.g., `internal/dto` or generated OpenAPI structs with zero server imports), or keep client DTOs standalone.
2. **`apps/native/internal/theme` is inaccessible outside `apps/native`**:
   - Generated theme tokens should live in a shared non-internal package if multiple Go clients consume them.
3. **NSGo Web Wasm size & splitting**:
   - Even with `wasm.split: always` and a dedicated `board` package, Go's Wasm binary stayed at **24.8 MB raw / 6.1 MB gzip / 4.8 MB Brotli** because shared `core`/`ui` dominates. Always configure HTTP `Content-Encoding: br` (not `.wasm.gzip` fallback) if shipping NSGo Web.
   - Also, React Transcript still ships a dual runtime (**1.02 MB JS / 323 KB gzip** + lazy Mermaid/KaTeX chunks).
4. **Shadow DOM CSS nuance with Tailwind v4**:
   - `@font-face` and `@property` must be hoisted to document `<head>`, and `:root` must be rewritten to `:host, :root` inside the shadow stylesheet.
   - Once hoisted/rewritten, Tailwind v4 utilities, fonts, and dark tokens worked cleanly with zero style leakage into NSGo Web.
5. **UI parity seams addressed during the spike**:
   - `ui.SidebarShell` (`SidebarShellInset`): passed `ChromeStyle` with the warm `sidebar` role (`#f2f0e7` / `#121211`) and aligned `Palette.Background` to `Card` (`#faf9f2` / `#24231f`) so the floating inset card shares one seamless surface with `<Transcript />`.
   - Restored Dex's desktop **3-column layout** using `ui.SidebarShell`'s built-in `Right` panel (272 px Sessions rail with pinned `Main chat`, `Recent` sessions, `+` New session button, `PanelRight` toggle, and `⌘⌥B` shortcut forwarded from both NSGo and Transcript).
   - `ui.Input` draws its own focus border via `StyleFunc` (`core.Style.Merge` treats `0` as unset), so the custom-framed Composer pill uses `core.Input` directly for a single crisp outer ring.
   - `Board` keeps a single visible content heading (no duplicate pane title bar heading), hides the right Sessions rail automatically, and toggles the header button to `Chat` when viewing `/board`.
   - `ui.Input` / `core.Input` expose `SubmitBehavior: core.SubmitBehaviorSubmit` + `OnSubmit` rather than `OnKeyDown`.
   - `transcript-embed.js` builds with `publicDir: false` so unrelated `apps/web/public/assets/` files (like `assets.go`) are not copied.

## Recommendation

**Go — conditionally, starting with incremental migration of shell/chrome and native-first evaluation:**

- The **dual-mode `TranscriptHost`** (`core.WebView` on native, `core.Native` + Shadow DOM on Web) is **solid, fast to build, and eliminates iframes on Web**.
- Visual and interaction consistency across shell + Transcript (light/dark tokens, typography, shortcuts, history routing, live SSE) is **high (~90%+)** and clearly viable.
- Before committing to replacing the production React Web client (`apps/web`):
  1. Extract pure-Go shared API DTOs (no `modernc.org/sqlite` / `tailscale` imports) and shared theme token package.
  2. Measure **mobile / 4G cold start** of the 4.8 MB Brotli Wasm + 323 KB gzip Transcript dual runtime vs current React SPA.
  3. Validate the same `TranscriptHost` boundary on **`ios_simulator`** and **`android`** (keyboard insets, safe areas, focus/Back, HTML Artifact preview sandboxing).
  4. Turn the remaining interactive Transcript features (`QuestionCard`, `TaskCard`, `VersionCard` preview/save, `loadOlder`) into explicit host-bridge events instead of direct React Query calls.
