# NSGo Hybrid UI Spike

Experimental client exploring a single cross-platform NSGo (`v0.7.0`) shell across macOS and Web while keeping complex interactive views (**full Chat `<SessionPage />` and `<TaskDetailPane embedded />`**) inside a single **keep-alive Web Surface**:

- **Desktop 3-column layout:** Left Bots Sidebar (`⌘B`, elevated `Search ⌘K` pill, `Board`, Bots, `Settings`) | Center Inset Card | Sibling Right 272px Sessions Rail (`⌘⌥B`, `+` New Session, only on Chat)
- **macOS (`macos_arm64`):** `nsgo.WindowMaterial(core.WindowMaterialSidebar)` with 48pt `ui.SidebarShell` titlebar, native app menu (`Edit` copy/paste + shortcuts), transparent left/right rails showing uniform vibrancy, and a persistent hidden-not-destroyed `core.WebView` loading `/transcript/transcript-embed.html`
- **iOS (`ios_simulator`):** Native `ui.TabShell` (`UITabBar` with SF Symbols: **Chat / Board / Settings**, Liquid Glass floating bar on iOS 26), top safe-area header, swipe-to-dismiss `ui.Sheet` Sessions/Bots drawer, `ui.TabBarInset(cx)` bottom clearance, and keep-alive `core.WebView` inside Tab 0
- **Web (`js/wasm`):** Same Go shell with warm/dark `sidebar` fill and a persistent `core.Native` open Shadow DOM root directly in the page (zero `<iframe>`), plus `PortalContainerContext` so `@base-ui/react` Popovers/Dropdowns/Dialogs/Tooltips/Drawers render styled inside ShadowRoot
- **Native workspace pages:** Deferred `board` (`Board`) and `settings` (`Settings`: Light/Dark appearance, Centered/Wide chat width synced live to the Web Surface)

See [SPIKE_REPORT.md](SPIKE_REPORT.md) for measured bundle sizes, cold-start timings, verification results, and trade-offs.

## Build

From the repository root:

```sh
# 1. Build the standalone React Web Surface into experiments/nsgo-hybrid/public/transcript/
cd apps/web && bunx --no-install vp build --config vite.transcript.config.ts && cd ../..

# 2. Build macOS, iOS Simulator, and Web targets
go tool nsgo build -target macos_arm64,ios_simulator,web ./experiments/nsgo-hybrid
```

Outputs are written to `experiments/nsgo-hybrid/dist/` (gitignored):

- `dist/Dex Hybrid Spike-0.1.0-macos_arm64/Dex Hybrid Spike.app`
- `dist/Dex Hybrid Spike-0.1.0-ios_simulator/Dex Hybrid Spike.app`
- `dist/Dex Hybrid Spike-0.1.0-web/`

## How to test

### Option A: Against an existing local Dex server (`http://127.0.0.1:18787`)

```sh
# Terminal 1: serve the built Web app + proxy /api and /transcript to your Dex server
go run ./experiments/nsgo-hybrid/preview -addr 127.0.0.1:19587 -api http://127.0.0.1:18787

# Browser: open http://127.0.0.1:19587/

# Terminal 2: launch the native macOS app
DEX_API_URL=http://127.0.0.1:19587 \
  "experiments/nsgo-hybrid/dist/Dex Hybrid Spike-0.1.0-macos_arm64/Dex Hybrid Spike.app/Contents/MacOS/Dex Hybrid Spike"
```

### Option B: Against a disposable `dex-e2e` server (`faux/echo` fake model)

```sh
TMP_DATA=$(mktemp -d)
DEX_FAKE_MODEL=1 go run -tags dex_e2e ./cmd/dex serve --host 127.0.0.1 --port 19586 --data-dir "$TMP_DATA"
# Assign faux/echo to the default bot:
curl -sS -X PUT http://127.0.0.1:19586/api/bots/default -H 'Content-Type: application/json' \
  -d '{"name":"Dex","provider":"faux","modelId":"echo","thinkingLevel":"off"}'
# Start preview proxy pointing at port 19586:
go run ./experiments/nsgo-hybrid/preview -addr 127.0.0.1:19587 -api http://127.0.0.1:19586
```

## Checks

```sh
go test -v ./experiments/nsgo-hybrid/...
go tool nsgo check -target macos_arm64,ios_simulator,web ./experiments/nsgo-hybrid
```
