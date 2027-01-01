# Workflow

## Implementation

- Get approval for new dependencies. Keep apps out of core and HTTP out of
  [engine](../../docs/dev/execution.md). Run one process per data directory.
- Only the engine controls execution. Reconcile native admission and receipts
  with the same request ID. Commit replies with Session settlement.
- Store settings only in `control.sqlite`. Follow [vault rules](../../docs/dev/skills-and-integrations.md#secret-vault).
- Change [OpenAPI](../../api/openapi.yaml) first. Run `mise run generate api`.
- Update affected architecture docs and [figures](../../docs/dev/development.md#diagrams)
  in the same commit.

## Database

Follow [data ownership](../../docs/dev/architecture.md#data-ownership).
Business and execution commit separately. Plugins cannot add tables.
Commit Events with their cursor and frozen batches with their submissions.

Add Goose Up/Down migrations in `internal/db/migrations/`. Use `STRICT` tables.
Never edit released migrations. Startup applies missing versions out of order.
Avoid cross-branch dependencies. Run `mise run generate db` and include the output.

## Delivery

Use `<scope>: <description>` for commits and PRs. After checks pass, open a
[PR](../../.github/pull_request_template.md) for authorized development unless
the task limits delivery. No issue or extra approval is required.
Publish issues, comments or labels only on request.

Require green CI before ready or merge. Get explicit permission to merge
(`--match-head-commit`), amend, force-push (`--force-with-lease` only),
[release](../../docs/dev/releasing.md#releases) or deploy.
