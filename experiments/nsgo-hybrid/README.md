# NSGo Hybrid UI Spike

Experimental client exploring a shared NSGo (`v0.7.0`) UI shell across macOS and Web while keeping only Chat Transcript rendered by the existing React `<Transcript />`:

- **Desktop 3-column layout:** Left Bots Sidebar (`⌘B`) | Center Inset Chat Canvas (native header + Transcript + native Composer) | Right 272px Sessions Rail (`⌘⌥B`, `+` New Session)
- **macOS (`macos_arm64`):** `core.WebView` loading `/transcript/transcript-embed.html`
- **Web (`js/wasm`):** `core.Native` mounting an open Shadow DOM root directly in the page (no `<iframe>`)

See [SPIKE_REPORT.md](SPIKE_REPORT.md) for measured bundle sizes, cold-start timings, verification results, and architectural trade-offs.

## Build

From the repository root:

```sh
# 1. Build the standalone React Transcript embed into experiments/nsgo-hybrid/public/transcript/
cd apps/web && bunx --no-install vp build --config vite.transcript.config.ts && cd ../..

# 2. Build both macOS and Web targets
go tool nsgo build -target macos_arm64,web ./experiments/nsgo-hybrid
```

Outputs are written to `experiments/nsgo-hybrid/dist/` (gitignored):

- `dist/Dex Hybrid Spike-0.1.0-macos_arm64/Dex Hybrid Spike.app`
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
go tool nsgo check -target macos_arm64,web ./experiments/nsgo-hybrid
```
