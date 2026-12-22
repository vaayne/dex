# Implementation

Read this before you change code, dependencies, native execution, or stored data.

- Go code follows the `use-modern-go` skill in `.agents/skills/`. New JSON code
  uses `encoding/json/v2`. IDs use the standard `uuid` package.
- A new dependency needs the user's approval. Prefer the standard library,
  then a dependency the repository already has.
- Keep shared core packages independent of `apps/`. See the
  [import boundaries](../../docs/dev/architecture.md#runtime-modules).
- Call `internal/engine.Bots` through typed Go methods with
  `engine.Ref{BotID, ID}`. Keep execution in process. Only the engine opens
  execution SQLite or calls PiG bot execution and storage. Run one Dex process
  per data directory. The engine does not import the HTTP API package.
- Native admission is the execution authority. Reconcile failed admission and
  failed receipt writes with the same request ID. Keep channel delivery facts
  in business storage and write replies in the Session settlement transaction.
- Store application settings in `control.sqlite`. Do not add a settings file
  or environment variable. Follow the [settings owners](../../docs/dev/bots.md#settings)
  and [vault and MCP contracts](../../docs/dev/skills-and-integrations.md#secret-vault).
- Change [OpenAPI](../../api/openapi.yaml) first for HTTP contract changes, then
  run `mise run generate api`. Keep `x-go-type` fields and Go JSON tags in sync.
  Do not edit `internal/api/server.gen.go`, `apps/web/src/api/generated/`, or
  `internal/db/sqlc/`. Run `mise run generate db` for query and schema changes.
- For a fix, find the other entry points with the same failure mechanism.
  Check affected callers, stored data, and tests.

Read the contracts for the code you change:

- [Execution](../../docs/dev/execution.md) for PiG, extension registration,
  and the single transcript projection.
- [Session input and recovery](../../docs/dev/sessions.md#input-and-replies)
  and [delivery gates](../../docs/dev/sessions.md#cross-bot-sessions) for
  admission, reconciliation, and cancellation.
- [Shared channel delivery](../../docs/dev/channels.md#shared-channels) for
  adapter ownership, source receipts, write checks, and the Outbox.
- [Tool environment and reload](../../docs/dev/skills-and-integrations.md#tool-environment-and-mcp)
  for resource scope, lock boundaries, and startup order.

## Cross-platform UI

For UI, navigation, interaction, or status changes, check and update Web
(desktop and mobile) and native clients (desktop, tablet, and mobile).
`DexShell/2` is the only supported native workspace protocol. Explain any platform-specific scope
in the PR. Follow the [Web UI rules](../../apps/web/AGENTS.md) and
[verification rules](verification.md).
