# Verification

Read this before you report work as complete.

- Run `mise run check:quick`; it selects the checks for the changed paths.
  Before a PR, run `mise run check`.
- `check:quick` skips `internal/app` tests and the race detector. When you
  change `internal/app` behavior, also run `go test ./internal/app -run <tests>`.
- `check:quick` and PR CI skip `mise run check:native`. Run it when you
  change dependencies, imports across packages, or the runtime.
- For web UI interaction, navigation, or browser flow changes, also run
  `mise run check:e2e`.
- Tests use the faux provider. A change to a provider or to model handling
  also needs a manual run against a real provider (`mise run dev:server`).
- Report each check that you ran with its result, and each check that you did
  not run with the reason.
