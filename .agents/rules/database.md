# Database

Read this before you change the schema, a migration, or a query.

- Add a migration with `goose -dir internal/db/migrations create <name> sql`.
  `db.Open` applies migrations on start. Checks reject a change to a released
  migration, a table without `STRICT`, and stale generated code.
- A release branch can ship a migration with a later version than main, and
  `db.Open` applies missing lower versions. A migration must not depend on a
  migration that another branch adds.
- Write queries in `internal/db/queries/`, then run `mise run generate:db`.
- Business and execution storage commit separately. Keep one request ID across
  both commits. See [data ownership](../../docs/dev/architecture.md#data-ownership).
