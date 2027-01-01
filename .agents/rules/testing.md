# Testing

Test observable behavior with the real engine, SQLite, HTTP and MCP.
No mocks. Fake only external services and providers. Isolate test data
and tool environments. Never use production data.

Start fixes with a failing regression test. Record the command and failure,
then rerun after the fix. For features, test the user scenario and contracts.

## Checks

Run `mise run check` before commits and PRs. It skips test suites.
Report failures and verification gaps.

- Docs only — check links, formatting and `git diff --check`. No runtime tests.
- Go — test affected packages. For runtime or dependency changes add
  `mise run check native`. Verify provider changes with a real provider.
- SQL — `mise run generate --check db` and `go test ./internal/db`.
- HTTP — `mise run generate --check api` and affected Go and Web tests.
- Web code — `mise run check web`. For interactions add `mise run e2e`.
- UI or bridge — `mise exec -- go test -race ./apps/native/...`.
  Check host and keyboard behavior where affected.
  For visual changes attach [before and after screenshots](../../docs/dev/design-system.md#browser-capture).
  Explain skipped `dev:screenshots` in the PR's `## Test`.
