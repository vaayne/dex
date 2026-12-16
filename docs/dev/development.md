# Development

This document is for developers who build, run, and test dex.

## Set up

1. Install [mise](https://mise.jdx.dev).
2. Run `mise install`.
3. Run `mise run install all` (installs dependencies, Git hooks, and pinned agent skills; run `mise run install` for dependencies only).

Run `mise run build` to create `bin/dex`.

## Bundled OAR

Run `mise run generate oar` to rebuild the [OAR CLI](../oar.md) after you
change the commit in `.mise/scripts/bundle-oar`. The task downloads that
revision and uses its pnpm lockfile. Commit the compressed JavaScript
input in `internal/cliproc/oar.mjs.gz`. Run `mise run generate --check oar`
to compare a clean build with that file. These tasks need network access,
so the default generation tasks skip OAR.

`mise run build` compiles the CLI and the Bun runtime into one executable.
Go embeds only the executable for the target OS and architecture. The first
cross-build can download Bun for the target. Release builds run
`mise run build oar all` for macOS and Linux on amd64 and arm64.

For direct Go builds, run `mise run build oar` first. Use a target such as
`mise run build oar linux/arm64` for a cross-build. Without generated files,
a direct Go build can only use an external OAR executable.

## Run

1. Run `mise run dev:server`. It builds the web UI and the development machine
   archives, then runs `dex --port 18787 --data-dir ~/.dex-dev`. It does not
   touch an installed dex on port 8787 or its data in `~/.dex`.
2. Open <http://127.0.0.1:18787>. The default bot timeline opens.
3. On Providers, add a built-in provider with its API key, or a custom one with its
   API (OpenAI Session Completions, OpenAI Responses, or Anthropic Messages), base
   URL, and key. Add more providers if you want.
4. In **Settings → General**, choose the default Bot's model.

Check: a new session answers a message, and the answer appears while the model
writes it.

To change the web UI with hot reload, run `mise run dev:server` and
`mise run dev:web` in two terminals, and open the address that `dev:web`
shows. It sends `/api/` to the server on port 18787. The binary embeds
`apps/web/dist`. Build and Go check tasks generate it; Git does not track it.

To try the UI without a provider, start the server with `DEX_FAKE_MODEL=1`
and choose `faux/echo`, or `faux/bash` to see tool calls.

For channel setup, see [Channels](channels.md).

Every `dev:server` run shares `~/.dex-dev`. For isolated data, such as a
second checkout or a clean first run, pass another data directory; later flags
win:

```sh
mise run dev:server -- --data-dir ~/.dex-dev-settings
mise run dev:server -- --data-dir "$(mktemp -d)" --port 18789
```

For concurrent dev servers, set different `--port` values and set
`DEX_API_URL` for each `dev:web`. To test an Outbound Machine, start the dev
server with `--require-token --stored-token` and follow the
[authenticated HTTPS setup](../remote-machines.md#put-dex-behind-https).
Run `.mise/scripts/dev-machine-release` to refresh the development archives after
a change to `cmd/dex-agent` or its service templates. See the [server CLI](../../README.md#run-and-manage-dex) for defaults outside development.

## Packaging and scripts

The dex-agent service templates are in `cmd/dex-agent/packaging/`. Both
GoReleaser and the development build put the templates at the root of each
dex-agent archive. The server embeds `internal/server/install-machine.sh` and
serves it at `/install-machine.sh`. The root `install.sh` is the public raw
GitHub entry point for installing dex. Run repository tasks through mise.

## Tasks

Run `mise tasks` for the full list. The main tasks:

| Task              | What it does                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------- |
| `install`         | Installs project dependencies (`install [all\|web\|go\|hooks\|skills]`)                                    |
| `format`          | Formats Go, Web, Markdown, and config files                                                                |
| `generate`        | Generates or drift-checks artifacts (`generate [--check] [db\|api\|theme\|genui\|plugins\|oar\|diagrams]`) |
| `check`           | Fast local gate (< 60 s) and pre-push check; also supports `pr`, `web`, `go`, `native`, and `apple`        |
| `check:full`      | Full checks (tests and cross-builds); Full Check CI runs them in parallel jobs                             |
| `e2e`             | Browser end-to-end tests in `apps/web/tests/` using `e2e` and the faux provider                            |
| `build`           | Builds `bin/dex` (`build [server\|web\|apple\|android]`)                                                   |
| `dev:server`      | Runs dex locally on port 18787 with data in `~/.dex-dev`                                                   |
| `dev:web`         | Starts the Web UI Vite dev server with the local API proxy                                                 |
| `dev:screenshots` | Seeded UI screenshots: `mise run dev:screenshots -- [--design] <out-dir> [<before-dir>]`                   |
| `release:bump`    | Bumps `VERSION` and rolls `[Unreleased]` in `CHANGELOG.md` into a dated section                            |

## Tests

The rules are in [testing](../../.agents/rules/testing.md). Go tests run the
native PiG engine with real SQLite stores. `internal/app` tests exercise HTTP,
channels, and business receipts. `internal/engine` tests cover durable input,
tools, extensions, transcript projection, and direct subscriptions. The faux
provider replaces only the model boundary. Platform tests use local HTTP or
stdio servers. They do not call production services.

See [Verification](../../.agents/rules/verification.md) to select checks.

Run `mise run e2e` to run the browser end-to-end tests in `apps/web/tests/`.
The suite builds `apps/web/dist`, starts `dex` with `DEX_FAKE_MODEL=1`, and
drives the UI with `@e2e-dev/web`. Data defaults to `apps/web/.e2e/data/`.
Set `DEX_E2E_DATA_DIR` to an empty directory for a fresh run.

A real-provider check is separate. Use a dedicated test data directory and
credentials for that check.

## Diagrams

Edit the diagram sources in `docs/assets/src/`, then run
`mise run generate diagrams`. Inspect the PNGs in `docs/assets/`. Keep each
source and its PNG in the same change.

## Debug

- Engine, model, and MCP errors use the dex process log. Logs must not expose
  credentials or substituted headers.
- Start `DEX_FAKE_MODEL=1 mise run dev:server -- --data-dir <dir>` to inspect
  native execution without provider credentials.
- Inspect business receipts in `control.sqlite`. Use engine history and watch
  methods to inspect execution state. Business code must not query bot
  execution tables.
- Each bot uses `<data dir>/agents/<id>/state.sqlite` and its own workspace.
  Stop dex before you copy a complete data directory for backup or inspection.
- Vault values are in `control.sqlite` as age ciphertext. Keep
  `<data dir>/vault/identity.txt` with any copy that must read them. If the
  identity is missing, restore it from the backup that matches the database.
- Dex imports the old `<data dir>/vault/*.age` files once and leaves them in
  place. They decrypt with the live identity, so delete them after the upgrade,
  and always after you rotate a leaked secret. A copy of the data directory
  includes these files. After the import, do not downgrade: the new build does
  not import secrets that an older build changes. If the identity is lost and
  you do not need the old secrets, delete the old `*.age` files and set the
  secrets again.

## More guides

- [CI and releases](releasing.md): CI shards, `mise run release:bump`, and the
  release workflow.
- [Teapot Precision](teapot-precision.md): UI file map and tests for Web and
  native hosts.
