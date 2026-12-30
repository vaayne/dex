# Project schema

> **Proposed storage contract.** [Product terms](projects.md) and
> [request routing](project-architecture.md) use this model. The SQL
> below is a design example. It does not run at startup.

Add one table and three required foreign keys to `control.sqlite`.
Store the Project of a file in its existing Artifact manifest.
Keep Bot ownership of execution separate from Project identity.

## Relationships

| Record     | Project                           | Bot                                                        |
| ---------- | --------------------------------- | ---------------------------------------------------------- |
| Session    | `sessions.project_id`             | `sessions.bot_id` runs it                                  |
| Task       | `tasks.project_id`                | `tasks.assignee_bot_id` owns delivery and review           |
| Automation | `automations.project_id`          | `automations.bot_id` runs the schedule                     |
| Artifact   | `artifact.json` holds `projectId` | Each Version records the Bot and Session that published it |

Each row has exactly one Project. One Bot can work in many Projects.
One Project can contain work by many Bots. No membership table is needed.

## Identity and Main lookup

Use the literal ID `personal` for the built-in Project. Generate UUIDv7
strings for other Projects. Keep IDs stable across renames. The built-in
Bot keeps ID `default`. The two IDs identify different records. Neither
record can be deleted. Protect them in the control service even when
they have no dependent rows.

Resolve Main with the existing unique key on `sessions(bot_id, channel_key)`.
Use [EnsureSession](../../internal/db/queries/queries.sql) on first open.

| Destination                               | `bot_id`  | `channel_key` | `project_id` |
| ----------------------------------------- | --------- | ------------- | ------------ |
| Personal or the existing Coordinator chat | `default` | `main`        | `personal`   |
| Another Project with ID P                 | `default` | `project:P`   | P            |
| Direct chat with Bot B                    | B         | `main`        | `personal`   |

Reserve the `project:` prefix for Coordinator. Check the returned
Session against all three values, including on conflict. Reject a
mismatch. Never rebind an existing transcript. Do not allocate
`project:personal`, store a second Main pointer or use a display name
as a key. Child and delivery Sessions keep their own keys.

## Control database

Use the repository's [SQLite driver and foreign key settings](../../internal/db/db.go).
Run these statements in one migration transaction after the existing
tables are available. The same sequence applies to fresh and populated
databases.

```sql
CREATE TABLE projects (
    id           TEXT PRIMARY KEY CHECK (length(id) > 0),
    name         TEXT NOT NULL CHECK (length(trim(name)) > 0),
    instructions TEXT NOT NULL DEFAULT '',
    runner_id    TEXT NOT NULL DEFAULT '',
    cwd          TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    CHECK (cwd = '' OR runner_id <> '')
) STRICT;

INSERT INTO projects (id, name, created_at, updated_at)
VALUES ('personal', 'Personal', unixepoch() * 1000, unixepoch() * 1000);

ALTER TABLE sessions ADD COLUMN project_id TEXT REFERENCES projects(id);
ALTER TABLE tasks ADD COLUMN project_id TEXT REFERENCES projects(id);
ALTER TABLE automations ADD COLUMN project_id TEXT REFERENCES projects(id);

UPDATE sessions SET project_id = 'personal';
UPDATE tasks SET project_id = 'personal';
UPDATE automations SET project_id = 'personal';

ALTER TABLE sessions ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE tasks ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE automations ALTER COLUMN project_id SET NOT NULL;

CREATE INDEX tasks_project_activity
    ON tasks(project_id, updated_at DESC, id DESC);
CREATE INDEX automations_project_created
    ON automations(project_id, created_at, id);
```

- Times use Unix milliseconds. The service validates nonblank names.
  Use the existing Runner and directory conventions. Empty values mean
  no Project override. A path requires an explicit Runner. A Runner
  alone selects the workspace there. Validate the target at use time.
- Keep model, provider and reusable instructions on Bots. Use
  `projects.instructions` for Project rules. Keep knowledge in the
  [memory repository](../dev/bots.md#memory) under the stable Project ID.
- Project lists use the [Board order](../../internal/db/queries/task_views.sql)
  for Tasks and the [schedule order](../../internal/db/queries/queries.sql)
  for Automations. Apply Project and Bot filters before pagination.
  The existing unique Session key already covers Main lookup.

## Write rules

Resolve `projectId` in control before the write. Every insert into
`sessions`, `tasks` or `automations` must supply a Project ID. The database has no default that could hide
a dropped Project on a retry.

1. Use the parent Session for a child or fork, the Task for delivery,
   and the Automation for a run. Otherwise use the originating Session
   or the Owner's explicit selection on a global create form.
2. Use `personal` for a direct chat, a global creation form with no
   selection or a legacy entry point with no Project context. This also
   covers a system Session with no parent work. Never use this rule to
   repair a missing reference on existing work. Reject an explicit empty,
   unknown, inaccessible or conflicting ID. An omitted list filter means
   all Projects.
3. Match Project and Bot when reusing an empty Session, starting a
   [delivery](../../internal/db/queries/task_delivery.sql) or binding a
   [schedule](../dev/automations.md#schedule-and-target). Check these
   relationships in the same write transaction. An ID foreign key
   verifies existence only.
4. Keep the Project fixed. Reassignment changes the Task's Assignee.
   Keep `task_sessions` and the Timeline on the same Task. Historical
   Sessions can belong to an earlier Assignee. Only the current delivery
   must match the current Assignee.
5. Keep the Bot and Project of a saved Automation fixed in this version.
   To switch either, disable the old schedule and create another.
   Resolve run history through `automation_runs.automation_id`, even
   for a skipped run with no Session. Do not duplicate the Project on
   runs, Timeline entries or Task links.

## Artifact storage

Extend [the existing file record](../../internal/artifact/store.go) at
`artifacts/<id>/artifact.json`. A new file created from Personal has
this shape.

```json
{ "name": "Export report", "projectId": "personal" }
```

- The first publish takes the Session's Project. Only a legacy manifest
  with an absent field reads as Personal. Reject an explicit invalid ID.
  Preserve the field and any `legacyName` on rename. Keep the current
  staged file commit. There is no second database catalog.
- A later publish by another Bot in the same Project adds a Version.
  Check the Project for both an explicit Artifact ID and automatic
  Session and path reuse. Reject a cross-Project append. Do not rewrite
  old Version metadata, bytes or URLs.
- Read the manifest before applying the list limit. Filter by Project
  on the manifest and by publishing Bot on matching Versions. Keep
  version links exact. Project grouping grants no additional access.
- The filesystem has no SQL foreign key. Validate the Project before
  publishing. Keep Project IDs permanent in this version. Removing a
  Project would require a policy for its files as well as its SQL rows.

## Upgrade and verification

Use a new Goose migration. Seed Personal before backfill. Bot setup can
run later because `projects` has no Bot foreign key. Keep foreign keys
enabled. Adding a foreign key with a non-null default fails on populated
tables. Add it first, backfill, then enforce `NOT NULL`. Check the
reserved key prefix for conflicts before enabling Project lookup.

The SQL uses `ALTER COLUMN ... SET NOT NULL`. Test it with the engine
pinned in [go.mod](../../go.mod). With sqlc 1.32, use column
overrides for the three `project_id` fields in [sqlc.yaml](../../sqlc.yaml)
to generate Go `string` fields. Check the insert parameters too.

- Compare counts, IDs, native execution links, Task numbers, schedule
  bindings and the Session watermark before and after upgrade. Reopen
  Personal twice and confirm the original Main ID and history.
- Check `PRAGMA foreign_key_check` and `PRAGMA integrity_check`.
  Test missing and invalid IDs, a reused Assignee across two Projects,
  a skipped run and a legacy Artifact with several publishers.
- [Bot removal](../../internal/db/bot_delete.go) currently deletes
  assigned Tasks and schedules explicitly. Before that cleanup, block
  removal while the Bot still owns either. Show the affected records.
  Preserve historical Artifacts. A Project foreign key alone cannot
  protect a Task that the service deletes directly.
- Take a matched backup of the database and files before rollout.
  Restore the matched backup if rollback would lose Project assignments.
  Never infer old Project membership from paths or names.
