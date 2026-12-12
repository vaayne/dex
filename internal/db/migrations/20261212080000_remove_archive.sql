-- +goose Up
-- Refuse unsupported workspaces rather than reactivating archived work.
CREATE TEMP TABLE archive_guard (archived_data_not_supported INTEGER CHECK (archived_data_not_supported = 0));
INSERT INTO archive_guard SELECT EXISTS (SELECT 1 FROM bots WHERE archived_at IS NOT NULL)
    OR EXISTS (SELECT 1 FROM questions WHERE action = 'archive' AND status IN ('open', 'answered'));
DROP TABLE archive_guard;

UPDATE monitors
SET state = 'cancelled', running = 0, outcome = 'session previously archived', updated_at = max(updated_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
WHERE state = 'scheduled' AND session_id IN (SELECT id FROM sessions WHERE archived_at IS NOT NULL);

UPDATE questions
SET status = 'dismissed', settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE status IN ('open', 'answered') AND session_id IN (SELECT id FROM sessions WHERE archived_at IS NOT NULL);

UPDATE automations SET enabled = 0, next_due_at = NULL, target_session_id = NULL
WHERE session = 'session' AND target_session_id IN (SELECT id FROM sessions WHERE archived_at IS NOT NULL);

DROP TRIGGER IF EXISTS discard_archived_telegram_albums;
DROP TRIGGER IF EXISTS discard_archived_telegram_effects;
DROP TRIGGER IF EXISTS cancel_archived_bot_monitors;
ALTER TABLE sessions DROP COLUMN archived_at;
ALTER TABLE bots DROP COLUMN archived_at;

ALTER TABLE sessions ADD COLUMN is_child INTEGER NOT NULL DEFAULT 0 CHECK (is_child IN (0, 1));
UPDATE sessions SET is_child = 1 WHERE parent_id IS NOT NULL;

CREATE TABLE session_id_watermark (id INTEGER PRIMARY KEY CHECK (id = 1), last_id INTEGER NOT NULL) STRICT;
INSERT INTO session_id_watermark (id, last_id) SELECT 1, coalesce(max(id), 0) FROM sessions;

-- +goose StatementBegin
CREATE TRIGGER guard_session_id_watermark BEFORE INSERT ON sessions
WHEN NEW.id <= (SELECT last_id FROM session_id_watermark WHERE id = 1)
BEGIN SELECT RAISE(ABORT, 'session id must exceed watermark'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER advance_session_id_watermark AFTER INSERT ON sessions
BEGIN UPDATE session_id_watermark SET last_id = max(last_id, NEW.id) WHERE id = 1; END;
-- +goose StatementEnd

CREATE TABLE bot_deletions (
    bot_id TEXT PRIMARY KEY,
    runner_id TEXT NOT NULL DEFAULT '',
    runner_sandbox_id TEXT NOT NULL DEFAULT '',
    legacy_vault_files TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(legacy_vault_files)),
    created_at INTEGER NOT NULL,
    last_error TEXT NOT NULL DEFAULT ''
) STRICT;

DROP TRIGGER task_entries_no_delete;
-- +goose StatementBegin
CREATE TRIGGER task_entries_no_delete BEFORE DELETE ON task_entries
WHEN EXISTS (SELECT 1 FROM tasks WHERE id = OLD.task_id)
BEGIN SELECT RAISE(ABORT, 'retract a Task entry with a tombstone'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER remove_deleted_task_entries AFTER DELETE ON tasks
BEGIN DELETE FROM task_entries WHERE task_id = OLD.id; END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP VIEW remove_archive_down AS SELECT 1 AS v;
-- +goose StatementBegin
CREATE TEMP TRIGGER remove_archive_down_trg INSTEAD OF INSERT ON remove_archive_down
BEGIN SELECT RAISE(ABORT, 'cannot downgrade after archive removal'); END;
-- +goose StatementEnd
INSERT INTO remove_archive_down VALUES (1);
