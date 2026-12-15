# Verification

Read this before you report work as complete.

During development, run targeted unit tests for the changed scope. Before a commit or PR, run `mise run check` (fast local gate, under 60 s). Leave full `-race` suites, `internal/app`, and cross-platform builds to `mise run check:full` or CI.

| Changed area                     | Smallest check                                                                |
| -------------------------------- | ----------------------------------------------------------------------------- |
| Go code or the PiG dependency    | `go test ./<pkg>` for changed packages, then `mise run check`                 |
| Migrations or queries            | `mise run generate --check db` and `go test ./internal/db`                    |
| HTTP contract                    | `mise run generate --check api`, targeted Go/Web tests, then `mise run check` |
| Web UI                           | `cd apps/web && bunx --no-install vp test run <file>`, then `mise run check`  |
| Documents and configuration only | `mise exec -- dprint check` or `mise run check`                               |
| Diagram sources                  | `mise run generate diagrams`, inspect PNGs, then `mise exec -- dprint check`  |
| Before a commit or PR            | `mise run check`                                                              |

`mise run check` (also run by the pre-push hook) runs static checks (`prek`, `dprint`, `.mise/scripts/check-testpolicy`), `mise run generate --check <target>` for artifacts whose inputs changed since `origin/main`, Web static checks for Web changes, and Go lint plus `go build ./...` for Go or embedded asset changes.

Run `mise run check:full` (or trigger Full Check in CI) when you need the full suite: `-race` Go tests, `internal/app`, full Web tests, and `mise run check native`.

Run `mise run check native` for runtime or dependency changes. It checks that removed backend paths stay absent. It also checks the [Go dependency boundaries](../../docs/dev/architecture.md#runtime-modules) and rejects PiG TUI, extension-host, and NSGo imports in the server. With `CGO_ENABLED=0`, it builds the server for Darwin and Linux on amd64 and arm64. It also builds the native app for Linux amd64.

For web UI interaction, navigation, or browser flow changes, also run `mise run e2e` (runs the `e2e` browser suite in `apps/web/tests/`). Neither `check` nor `check web` runs browser tests. Report a failed browser task as a verification gap even when the aggregate check passes.

A change to a provider or to model handling also needs a manual run against a real provider (`mise run dev:server`, with a key in Settings), because the tests use the faux provider. Report that run, or report that you did not do it.

Report each check that you ran with its result, and each check that you did not run with the reason.
