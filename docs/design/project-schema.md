# Project schema

> Proposed storage contract for [Projects](projects.md) and
> [request routing](project-architecture.md). The SQL shows the target
> and the upgrade order. This document does not change the running app.

Start with no Projects. Add one table and three nullable references to
`control.sqlite`. Keep existing Bot IDs, Bot homes and execution stores.
A Project ID always refers to an actual Project.

| Record     | Optional Project                  | Bot relationship                                      |
| ---------- | --------------------------------- | ----------------------------------------------------- |
| Session    | `sessions.project_id`             | `sessions.bot_id` runs it                             |
| Task       | `tasks.project_id`                | `tasks.assignee_bot_id` owns delivery and review      |
| Automation | `automations.project_id`          | `automations.bot_id` runs the schedule                |
| Artifact   | `artifact.json` holds `projectId` | Each Version records its publisher and source Session |

## Bot fields

Keep the [existing Bot](../dev/bots.md#bots-and-http-api) record. Reserve
`default` for Dex and `coordinator` for the Project coordinator. Use
UUIDv7 strings for custom Bot IDs. Names can change. Neither built-in
Bot can be deleted. A Bot has no `project_id`, membership list or role
column. The [home](../../internal/bot/bot.go) follows from the data
directory and Bot ID. Do not store a host path for it.

| Fields                                                                                   | SQLite type and rule                                                                                                      |
| ---------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `id`, `name`, `avatar`, `instructions`                                                   | TEXT. Primary key on ID. Require a name. Empty avatar or instructions use the current defaults.                           |
| `model_provider`, `model_id`, `thinking_level`, `fallback_provider`, `fallback_model_id` | TEXT. Keep each provider and model together. Empty strings mean unset. Keep the current effort values and fallback rules. |
| `context_window`, `primary_notification_target`                                          | Optional positive INTEGER and optional TEXT, respectively.                                                                |
| `created_at`                                                                             | Required INTEGER in Unix milliseconds.                                                                                    |

The Project migration leaves `bots.runner_id` and `bots.cwd` in place
for existing work. See [workdir compatibility](#workdir-compatibility)
before retiring them. A Project cannot change a Bot's settings.

## Session fields

Keep the [Session ID allocator](../../internal/db/queries/queries.sql).
Use the existing column types and checks. The only addition for Project
routing is the nullable foreign key.

| Fields                                                  | SQLite type and rule                                                                                                                       |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `id`, `bot_id`, `project_id`, `channel_key`             | INTEGER primary key, required TEXT Bot reference, optional TEXT Project reference and required TEXT key. Retain uniqueness on Bot and key. |
| `title`, `model_provider`, `model_id`, `thinking_level` | TEXT. Empty title is valid. Unset model and effort use Bot defaults.                                                                       |
| `parent_id`, `forked_from`, `execution_id`              | Optional INTEGERs. Keep the parent foreign key, historical fork ID and native execution link. Execution IDs are local to one Bot.          |
| `created_at`, `seen_at`, `abort_pending`                | INTEGERs. Use Unix milliseconds, zero for unseen and 0 or 1 for pending abort.                                                             |

Expose an optional `workdir` on a Session for an explicit override.
Keep the execution binding separate from this choice. Preserve the
native execution ID and receipt rules in [Sessions](../dev/sessions.md).

## Project fields and relationships

Use a UUIDv7 string for each Project ID. A name is sufficient for
creation. Resolve navigation by ID. Names can be the same. The
icon and description are optional display data. Store Project rules
in `instructions`. Keep notes under the stable ID in the [memory
repository](../dev/bots.md#memory). Omit model, provider, Bot selection,
repository and fixed Runner columns.

Apply this block in one new Goose migration. Use the repository's
[SQLite driver](../../internal/db/db.go) with foreign keys enabled.
Existing rows have a null Project reference. No placeholder Project
or new Bot is needed during the migration.

```sql
ALTER TABLE sessions ADD COLUMN project_id TEXT
    REFERENCES projects(id) DEFERRABLE INITIALLY DEFERRED
    CHECK (channel_key <> 'main' OR project_id IS NULL);
CREATE UNIQUE INDEX sessions_project_pair ON sessions(project_id, id);

CREATE TABLE projects (
    id              TEXT PRIMARY KEY CHECK (length(id) > 0),
    name            TEXT NOT NULL CHECK (length(trim(name)) > 0),
    icon            TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    instructions    TEXT NOT NULL DEFAULT '',
    main_session_id INTEGER NOT NULL,
    workdir         TEXT CHECK (workdir IS NULL OR json_valid(workdir)),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    FOREIGN KEY (id, main_session_id) REFERENCES sessions(project_id, id)
) STRICT;

ALTER TABLE tasks ADD COLUMN project_id TEXT REFERENCES projects(id);
ALTER TABLE automations ADD COLUMN project_id TEXT REFERENCES projects(id);

CREATE INDEX tasks_project_activity
    ON tasks(project_id, updated_at DESC, id DESC);
CREATE INDEX automations_project_created
    ON automations(project_id, created_at, id);
```

## Identity and Main lookup

| Destination                    | `bot_id`      | `channel_key` | `project_id` |
| ------------------------------ | ------------- | ------------- | ------------ |
| Dex direct chat                | `default`     | `main`        | NULL         |
| Coordinator's own review inbox | `coordinator` | `main`        | NULL         |
| Direct chat with custom Bot B  | B             | `main`        | NULL         |
| Project P                      | `coordinator` | `project:P`   | P            |

Keep the [existing Main lookup](../../internal/session/timeline.go) for
Bots. Return the resolved Session ID. Project reads always use
`projects.main_session_id`. Reserve the `project:` prefix for Project
Mains. This keeps them outside the empty `chat:` reuse path and the
[Bot Main permission check](../../internal/task/acl.go).

1. On Project creation, allocate a stable Project ID. In a single writer
   transaction, ensure Coordinator exists and insert its Project Session
   with the next ID from `session_id_watermark`. Start with no parent,
   fork, execution or model override. Do not start a model request.
2. Insert the Project with the returned Session ID. Commit both records
   together. The deferred reference permits the first insert. The
   composite foreign key prevents a link to another Project or a direct
   chat. Roll back the entire transaction on failure.
3. Validate the exact Bot, key, Project and Session IDs in control. A
   delivery Session in the same Project could pass the foreign key alone.
   Reject a child, fork, delivery or schedule-owned Session as Main.
   Protect the mapping from reassignment, reuse and independent deletion.
4. Reopening a Project reads the saved pair. For a retry of creation,
   reuse the same request identity and Project ID. Return the original
   pair only for an exact match. A conflict or missing record is an error.
   A rename changes neither ID. Clearing context keeps both IDs.

## Write rules

Resolve the optional Project in control before a write. Keep explicit
absence distinct from a failed lookup. Compare nullable IDs with SQLite
`IS` in reuse and binding checks.

- A direct Bot chat, an unbound system request or a global creation form
  without a selection supplies null. A Project entry supplies its ID.
  Reject empty, unknown, forbidden or conflicting references. If a
  Project is required by the source, a missing reference must fail.
- A child or fork uses its parent or source. A Task delivery uses its
  Task. A scheduled run uses its Automation. All other work from a
  Session uses that Session. Check the Bot and optional Project before
  [delivery reuse](../../internal/db/queries/task_delivery.sql), empty
  chat reuse or [schedule binding](../dev/automations.md#schedule-and-target).
  Repeat the check in the write transaction. Project work cannot reuse
  a direct Session. For a retry, use the stored source. Never convert
  an unresolved Project reference to null.
- Reassignment changes the Task Assignee. Keep the Project, Task ID,
  Timeline and earlier Session links. Only the current delivery must
  match the current Assignee. Review wakes reference the Task and
  leave the recipient Bot's Main outside Projects.
- Keep a saved Automation's Bot and Project fixed in this version.
  Disable it and create another to change either. Read run history
  through `automation_runs.automation_id`, including a skipped run
  with no Session. Keep the original run location.
- Omit a list filter for all work. Use `project_id IS NULL` for
  **No project** and equality for a specific Project. Combine with
  Bot filters before [Task](../../internal/db/queries/task_views.sql)
  or [schedule](../../internal/db/queries/queries.sql) pagination.

## Workdir compatibility

Use one optional value for the Runner and directory. For example,
`{"runnerId":"machine-1","path":"/src/cherry"}` selects a directory
on a registered Runner. Store the pair as a JSON object in
`projects.workdir`. SQL NULL means no selection. Use `local` for an
explicit local selection. An empty path selects the executing Bot's
workspace on that Runner. Reject a path without a Runner. Validate the
object, canonical ID, allowed Runner type and path in control. JSON
syntax alone does not check the object.

The first migration can use the existing `runner_id` and `cwd` pairs
on Sessions and Automations behind the same API. Resolve old direct
work with the [existing location rules](../../internal/session/runners.go).
A Project request must skip legacy Bot defaults, including when the
Project has no workdir. New Bots start with their own workspace. Stop
copying the default Bot's directory. Keep the [execution rules](project-architecture.md#home-workdir-and-execution)
for every path.

### Retire the old location columns

This step is independent of Project creation. First update the Runner
lookup, pairing, [removal checks](../../internal/db/queries/runners.sql),
Session tools, channel handlers, schedule checks and API clients. Keep
an unavailable Runner reference visible. Never replace it with local.
Before conversion, settle pending inputs, running processes and stops.
Keep old settings until every consumer can read the new form.

Within one transaction, save each existing direct selection or inherited
location as an explicit override. For a Project Session or schedule,
keep a missing override null. Leave the workdir null if neither the Bot
nor the work has an explicit location. A bound schedule keeps using
its target. Preserve the Bot's effective location for a legacy direct
Main that has not yet been opened. If the Bot has an explicit location,
create the missing Main with the existing allocator before conversion.

```sql
ALTER TABLE sessions ADD COLUMN workdir TEXT
    CHECK (workdir IS NULL OR json_valid(workdir));
ALTER TABLE automations ADD COLUMN workdir TEXT
    CHECK (workdir IS NULL OR json_valid(workdir));

UPDATE sessions AS s
SET workdir = json_object(
    'runnerId', coalesce(nullif(s.runner_id, ''), nullif(b.runner_id, ''), 'local'),
    'path', CASE WHEN s.runner_id <> '' THEN s.cwd
                 ELSE coalesce(nullif(s.cwd, ''), b.cwd) END)
FROM bots AS b
WHERE b.id = s.bot_id
  AND (s.runner_id <> '' OR
       (s.project_id IS NULL AND (s.cwd <> '' OR b.runner_id <> '' OR b.cwd <> '')));

UPDATE automations AS a
SET workdir = json_object(
    'runnerId', coalesce(nullif(a.runner_id, ''), nullif(b.runner_id, ''), 'local'),
    'path', CASE WHEN a.runner_id <> '' THEN a.cwd
                 ELSE coalesce(nullif(a.cwd, ''), b.cwd) END)
FROM bots AS b
WHERE b.id = a.bot_id AND a.session <> 'session'
  AND (a.runner_id <> '' OR
       (a.project_id IS NULL AND (a.cwd <> '' OR b.runner_id <> '' OR b.cwd <> '')));

ALTER TABLE sessions DROP COLUMN runner_id;
ALTER TABLE sessions DROP COLUMN cwd;
ALTER TABLE automations DROP COLUMN runner_id;
ALTER TABLE automations DROP COLUMN cwd;
ALTER TABLE bots DROP COLUMN runner_id;
ALTER TABLE bots DROP COLUMN cwd;
```

During coexistence, require an explicit Runner on any Project override.
Stop conversion if a Project row has a path without a Runner. Verify
the effective location for each row before dropping the old columns.
Do not change historical run locations or CLI receipts. After conversion
the Bot has no configured project directory. Its home stays in place.

## Artifact storage

Add the optional Project ID to the [existing manifest](../../internal/artifact/store.go)
at `artifacts/<id>/artifact.json`. The following file belongs to a Project.

```json
{ "name": "Export report", "projectId": "01961c0e-6637-7000-8000-000000000001" }
```

- A first publish uses the Session's optional Project ID. Omit the field
  outside a Project. Legacy manifests with no field keep that meaning.
  Reject an invalid or unknown explicit ID. Preserve `projectId` and
  `legacyName` on rename and keep the staged file commit.
- Check the same optional Project on explicit ID and automatic path
  reuse. Another Bot may add a Version within that scope. Reject a
  different Project ID, including a change to or from null. Preserve
  Version bytes, publisher, source Session and links.
- Filter on the manifest before limiting results. A Bot filter matches
  the publisher of a Version. Keep the file store as the only catalog.
  Project grouping grants no access. Keep Project IDs permanent until
  deletion can handle both file references and database records.

## Upgrade and verification

- Check existing IDs and reserved keys. Preserve the default Bot even
  if its name changed. Do not infer Project membership from names,
  paths or links. Use the same migration on fresh and populated databases.
- Generate queries with [sqlc](../../sqlc.yaml). Verify nullable
  `project_id` on all three models and input parameters. Verify the
  required integer `main_session_id`. Check the Session watermark,
  Task numbers and links, run history and all native execution IDs.
- Check `PRAGMA foreign_key_check` and `PRAGMA integrity_check`. Test
  rollback before the Project insert, two Projects using one Bot,
  a wrong Main, missing targets and null mismatches. Test old paths
  with inherited, pinned and offline Runners. Keep the [acceptance
  scenarios](project-architecture.md#acceptance-checks) for implementation.
- [Bot removal](../../internal/db/bot_delete.go) currently deletes
  assigned Tasks and schedules explicitly. Block removal while a Bot
  owns either and show the affected records. Preserve historical files.
- Back up the database and files together before rollout. If rollback
  would discard assignments or settings, restore the matched backup.
