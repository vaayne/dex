-- +goose Up
-- Dex removed the legacy Go GitHub and Email plugins. Their Events, links, held Events, and
-- Timeline entries stay. Close their open waits, because no plugin can resolve them now. Add one
-- Timeline entry for each affected Task and plugin, including waits of settings that were deleted
-- earlier. A wait that is resolved or already closed does not change.
INSERT INTO task_entries (task_id, seq, kind, actor_kind, content, created_at)
SELECT id, next_entry_seq, 'note', 'system', 'Closed waits because Dex removed the legacy GitHub plugin.', CAST(unixepoch('subsec') * 1000 AS INTEGER)
FROM tasks WHERE id IN (SELECT task_id FROM task_waits
  WHERE namespace GLOB 'github.com/repository/*' AND resolved_by IS NULL AND closed_at IS NULL);
UPDATE tasks SET next_entry_seq = next_entry_seq + 1, revision = revision + 1,
  updated_at = max(updated_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
WHERE id IN (SELECT task_id FROM task_waits
  WHERE namespace GLOB 'github.com/repository/*' AND resolved_by IS NULL AND closed_at IS NULL);
UPDATE task_waits SET closed_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE namespace GLOB 'github.com/repository/*' AND resolved_by IS NULL AND closed_at IS NULL;

INSERT INTO task_entries (task_id, seq, kind, actor_kind, content, created_at)
SELECT id, next_entry_seq, 'note', 'system', 'Closed waits because Dex removed the legacy Email plugin.', CAST(unixepoch('subsec') * 1000 AS INTEGER)
FROM tasks WHERE id IN (SELECT task_id FROM task_waits
  WHERE namespace GLOB 'email/*' AND resolved_by IS NULL AND closed_at IS NULL);
UPDATE tasks SET next_entry_seq = next_entry_seq + 1, revision = revision + 1,
  updated_at = max(updated_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
WHERE id IN (SELECT task_id FROM task_waits
  WHERE namespace GLOB 'email/*' AND resolved_by IS NULL AND closed_at IS NULL);
UPDATE task_waits SET closed_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE namespace GLOB 'email/*' AND resolved_by IS NULL AND closed_at IS NULL;

-- Drop the plugin tables with their settings and credentials. An old database can have them with
-- or without the plugin_ prefix. Drop a referencing table before the table that it refers to.
DROP TABLE IF EXISTS plugin_email_imap_pulls;
DROP TABLE IF EXISTS email_imap_pulls;
DROP TABLE IF EXISTS plugin_email_sources;
DROP TABLE IF EXISTS email_sources;
DROP TABLE IF EXISTS plugin_github_review_pulls;
DROP TABLE IF EXISTS github_review_pulls;
DROP TABLE IF EXISTS plugin_github_webhook_settings;
DROP TABLE IF EXISTS github_webhook_settings;
DROP TABLE enabled_plugins;
DROP TABLE applied_plugin_migrations;

-- +goose Down
-- The plugin settings and credentials cannot be restored, and the closed waits stay closed. Give
-- an older build empty tables, so it starts with no Go plugin. Restore the data backup from before
-- the upgrade to get the old settings back.
CREATE TABLE enabled_plugins (
  name TEXT PRIMARY KEY CHECK (name GLOB '[a-z]*' AND name NOT GLOB '*[^a-z]*')
) STRICT;
CREATE TABLE applied_plugin_migrations (
  plugin TEXT NOT NULL CHECK (plugin GLOB '[a-z]*' AND plugin NOT GLOB '*[^a-z]*'),
  version INTEGER NOT NULL CHECK (version >= 0),
  applied_at INTEGER NOT NULL,
  PRIMARY KEY (plugin, version)
) STRICT;
