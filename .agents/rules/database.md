# Database

Read this before you change the schema, a migration, or a query.

The shared core uses SQLite (`modernc.org/sqlite`, no cgo). Follow
[data ownership](../../docs/dev/architecture.md#data-ownership). Keep stable
request IDs across the separate business and execution commits.
`sessions.execution_id` links a business Session to its native conversation.

- `internal/db/migrations/` is the core schema. Goose migrations are
  plain SQL with `-- +goose Up` and `-- +goose Down` sections. Create one with
  `goose -dir internal/db/migrations create <name> sql`.
- dex has no separate deploy step, so `db.Open` applies the migrations on
  start. Never edit a migration that a released build applied; add a new one.
- A release branch can ship a migration with a later version than migrations
  on main, so `db.Open` also applies lower versions that are missing. A
  migration must not depend on a migration that another branch adds.
- `plugins`, `event_subscriptions`, `event_batches`, and `bot_plugin_tools` are core tables.
  JS Plugins cannot add tables. Commit poll Events with their cursor. Commit a
  frozen triage batch with its submission. See [Plugins](../../docs/dev/plugins.md).
- Write queries in `internal/db/queries/`. Run `mise run generate db` and commit
  `internal/db/sqlc/`. `mise run generate --check db` fails when the committed code
  differs from the generated code.
- Use `STRICT` tables.
