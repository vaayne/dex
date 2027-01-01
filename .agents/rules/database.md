# Database

Follow [data ownership](../../docs/dev/architecture.md#data-ownership).
Business and execution share SQLite but commit separately. Keep request IDs
stable. Plugins cannot add tables. Commit poll Events with their cursor and
each frozen batch with its submission.

- Add Goose SQL in `internal/db/migrations/` with `-- +goose Up` and
  `-- +goose Down`. Use `STRICT` tables. Never edit released migrations.
  `db.Open` applies missing versions at startup, even below the latest one.
  Avoid dependencies on other branches.
- Put queries in `internal/db/queries/`. After schema or query changes run
  `mise run generate db` and include `internal/db/sqlc/`.
