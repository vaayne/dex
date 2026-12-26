# Verification

Run the smallest checks that cover the changed behavior during development.
Before a commit or PR, run `mise run check`.

| Changed area                     | Checks                                                                                             |
| -------------------------------- | -------------------------------------------------------------------------------------------------- |
| Go code or the PiG dependency    | `go test ./<pkg>` for changed packages                                                             |
| Migrations or queries            | `mise run generate --check db` and `go test ./internal/db`                                         |
| HTTP contract                    | `mise run generate --check api` and targeted Go and Web tests                                      |
| Web                              | `mise run check web`; use `cd apps/web && bunx --no-install vp test run <file>` for targeted tests |
| Web UI, native shell, or bridge  | `mise exec -- go test -race ./apps/native/...` and `mise run check` for Web alignment              |
| Documents and configuration only | `mise exec -- dprint check` or `mise run check`                                                    |
| Diagram sources                  | `mise run generate diagrams`, inspect PNGs, then `mise exec -- dprint check`                       |

`mise run check` is the fast local gate (target under 60 s). It skips test
suites and cross-builds. The pre-push hook blocks a push on failure. Check
runs on PRs. On `main`, it keeps browser coverage and seeds the PR cache.

Use `mise run check:full` or Full Check in CI for Go race tests, `internal/app`,
full Web tests, and cross-builds. Every push to `main` runs Full Check.
Release can reuse a complete success for the same commit. Trigger Full Check
manually when a PR needs these results before merge. Scheduled Nightly runs
the Apple and Android checks.

Run `mise run check native` for runtime or dependency changes. It checks the
[Go dependency boundaries](../../docs/dev/architecture.md#runtime-modules),
removed backend paths, and builds for supported targets with cgo disabled.

For [cross-platform UI changes](implementation.md#cross-platform-ui), check
Web and native clients, including the `DexShell/2` workspace and host bridge.
For Web interaction, navigation, or browser flow changes, run `mise run e2e`
for the tests in `apps/web/tests/`. Browser tests run separately from `check`
and `check web`. Report a failed browser task even if the aggregate check passes.

For changes to how the Web UI looks, capture the base and PR branches with
`mise run dev:screenshots -- <out-dir> [<before-dir>]`. The task starts a faux
server and writes six PNGs, including a 390 px light viewport. It uses
standard Web settings without native user agents or focus simulation.
With `<before-dir>`, it also writes `compare-<name>.png` files. Attach the comparison images to the PR. Use the
[design capture matrix](../../docs/dev/design-system.md#browser-capture)
for Dark mode and native shells. Check native-host and keyboard behavior
when those areas change.

For a provider or model handling change, run `mise run dev:server` with a
real provider key in Settings and verify the affected behavior. Automated
tests use the faux provider.

Report each check and its result. Give the reason for each relevant check
you skipped. For a behavior fix, include the command and assertion failure
from the [test without the fix](testing.md#policy).
