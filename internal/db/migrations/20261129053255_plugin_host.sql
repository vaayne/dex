-- +goose Up
DROP TABLE IF EXISTS plugin_webhook_sources;
DROP TABLE IF EXISTS webhook_sources;
DELETE FROM enabled_plugins WHERE name = 'webhook';
DELETE FROM applied_plugin_migrations WHERE plugin = 'webhook';

ALTER TABLE task_waits ADD COLUMN closed_at INTEGER;
DROP INDEX task_waits_open;
CREATE INDEX task_waits_open ON task_waits(task_id, namespace, object_type, object_key, event_type)
WHERE resolved_by IS NULL AND closed_at IS NULL;

-- Add one Timeline entry for each affected Task, including waits of Sources that were deleted earlier.
INSERT INTO task_entries (task_id, seq, kind, actor_kind, content, created_at)
SELECT id, next_entry_seq, 'note', 'system', 'Closed waits because Dex removed the legacy Webhook plugin.', CAST(unixepoch('subsec') * 1000 AS INTEGER)
FROM tasks WHERE id IN (SELECT task_id FROM task_waits WHERE namespace GLOB 'webhook/*' AND resolved_by IS NULL);
UPDATE tasks SET next_entry_seq = next_entry_seq + 1, revision = revision + 1,
  updated_at = max(updated_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
WHERE id IN (SELECT task_id FROM task_waits WHERE namespace GLOB 'webhook/*' AND resolved_by IS NULL);
UPDATE task_waits SET closed_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE namespace GLOB 'webhook/*' AND resolved_by IS NULL;

CREATE TABLE plugins (
  name TEXT PRIMARY KEY,
  package BLOB NOT NULL,
  digest TEXT NOT NULL,
  manifest TEXT NOT NULL CHECK (json_valid(manifest)),
  enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
  config TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config)),
  generation INTEGER NOT NULL DEFAULT 1
) STRICT;

CREATE TABLE plugin_sources (
  id TEXT PRIMARY KEY,
  plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
  name TEXT NOT NULL,
  enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
  config TEXT NOT NULL CHECK (json_valid(config)),
  generation INTEGER NOT NULL DEFAULT 1,
  task_bot_id TEXT NOT NULL DEFAULT '',
  hold_unmatched INTEGER NOT NULL CHECK (hold_unmatched IN (0, 1)),
  last_run INTEGER,
  last_error TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX plugin_sources_by_plugin ON plugin_sources(plugin_name, name, id);

-- +goose Down
-- The old Source credentials cannot be restored. Keep the Timeline history.
DROP TABLE plugin_sources;
DROP TABLE plugins;
DROP INDEX task_waits_open;
ALTER TABLE task_waits DROP COLUMN closed_at;
CREATE INDEX task_waits_open ON task_waits(task_id, namespace, object_type, object_key, event_type)
WHERE resolved_by IS NULL;
