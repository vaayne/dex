# Verification

For fixes, find all entry points with the same failure. Check callers
and stored data. Show the failure before the fix and a pass after it.
Exercise feature scenarios and contracts. Preserve refactor behavior.
Report results, failure evidence and reasons for gaps. Finish independent work.

Run applicable checks below. Before commits or PRs run `mise run check`.
This fast gate skips suites and cross-builds. See [CI](../../docs/dev/releasing.md#ci-checks)
for PR checks and Full Check (`mise run check:full` locally).

- Docs/config only — `mise exec -- dprint check` or the fast gate.
- Go or harness — `go test ./<pkg>`. Build missing embedded assets
  with `mise run build web` and `mise run build dexoar` first.
  Runtime or dependencies also need
  `mise run check native`. For provider changes verify a real provider
  with `mise run dev:server` and a key in Settings.
- SQL — `mise run generate --check db` and `go test ./internal/db`.
- HTTP — `mise run generate --check api` and affected Go and Web tests.
- Web code — `mise run check web`. For interactions, navigation or flows
  also run `mise run e2e`. Report browser failures separately.
- UI, shell or bridge — fast gate and `mise exec -- go test -race ./apps/native/...`.
  Check [parity](implementation.md#cross-platform-ui), host and keyboard behavior.
  For visual changes capture base and branch with
  `mise run dev:screenshots -- <out-dir> [<before-dir>]`. Attach comparisons.
  Follow the [capture matrix](../../docs/dev/design-system.md#browser-capture).
  For non-test Web components or routes attach GitHub images or explain
  skipped `dev:screenshots` in the PR's `## Test`.
