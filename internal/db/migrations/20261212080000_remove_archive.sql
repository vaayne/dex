-- +goose Up
CREATE TEMP VIEW remove_archive_guard AS SELECT 1 AS v;
-- +goose StatementBegin
CREATE TEMP TRIGGER remove_archive_guard_trg INSTEAD OF INSERT ON remove_archive_guard
WHEN EXISTS (SELECT 1 FROM bots WHERE archived_at IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'archived bots exist; run "dex purge-archived-bots" (dry-run, then --execute) before starting this version');
END;
-- +goose StatementEnd
INSERT INTO remove_archive_guard VALUES (1);
DROP TRIGGER remove_archive_guard_trg;
DROP VIEW remove_archive_guard;

UPDATE monitors
SET state = 'cancelled', running = 0, outcome = 'session previously archived', updated_at = max(updated_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
WHERE state = 'scheduled' AND session_id IN (SELECT id FROM sessions WHERE archived_at IS NOT NULL);

UPDATE questions
SET status = 'dismissed', settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE status IN ('open', 'answered') AND session_id IN (SELECT id FROM sessions WHERE archived_at IS NOT NULL);

UPDATE automations SET enabled = 0, next_due_at = NULL, target_session_id = NULL
WHERE session = 'session' AND target_session_id IN (SELECT id FROM sessions WHERE archived_at IS NOT NULL);

UPDATE sessions
SET seen_at = max(seen_at, archived_at, coalesce((SELECT max(settled_at) FROM submissions WHERE session_id = sessions.id), 0))
WHERE archived_at IS NOT NULL;

CREATE TEMP TABLE remove_archive_main_questions (session_id INTEGER PRIMARY KEY) STRICT;
INSERT OR IGNORE INTO remove_archive_main_questions
SELECT q.session_id FROM questions q JOIN sessions s ON s.id = q.session_id
WHERE q.action = 'archive' AND q.queued = 0 AND q.status IN ('open', 'answered') AND s.channel_key = 'main';

UPDATE questions
SET status = 'dismissed', settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE action = 'archive' AND status IN ('open', 'answered');
UPDATE questions SET action = NULL, action_bot_id = NULL, approve_text = NULL WHERE action = 'archive';

UPDATE questions SET queued = 0
WHERE rowid IN (
    SELECT min(q.rowid) FROM questions q
    JOIN submissions s ON s.id = q.source_submission_id
    JOIN remove_archive_main_questions m ON m.session_id = q.session_id
    WHERE q.queued = 1 AND q.status = 'open' AND s.status = 'done'
      AND NOT EXISTS (SELECT 1 FROM questions active
                      WHERE active.session_id = q.session_id AND active.queued = 0 AND active.status IN ('open', 'answered'))
    GROUP BY q.session_id
);
DROP TABLE remove_archive_main_questions;

DROP TRIGGER IF EXISTS discard_archived_telegram_albums;
DROP TRIGGER IF EXISTS discard_archived_telegram_effects;
DROP TRIGGER IF EXISTS cancel_archived_bot_monitors;
ALTER TABLE sessions DROP COLUMN archived_at;
ALTER TABLE bots DROP COLUMN archived_at;

ALTER TABLE sessions ADD COLUMN is_child INTEGER NOT NULL DEFAULT 0 CHECK (is_child IN (0, 1));
CREATE TABLE IF NOT EXISTS purge_child_sessions (session_id INTEGER PRIMARY KEY) STRICT;
UPDATE sessions SET is_child = 1
WHERE parent_id IS NOT NULL OR id IN (SELECT session_id FROM purge_child_sessions);
DROP TABLE purge_child_sessions;

CREATE TABLE IF NOT EXISTS session_id_watermark (id INTEGER PRIMARY KEY CHECK (id = 1), last_id INTEGER NOT NULL) STRICT;
INSERT INTO session_id_watermark (id, last_id)
VALUES (1, coalesce((SELECT max(id) FROM sessions), 0))
ON CONFLICT (id) DO UPDATE SET last_id = max(last_id, excluded.last_id);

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
DROP TRIGGER task_entries_no_update;
ALTER TABLE task_entries RENAME TO task_entries_previous;
CREATE TEMP TABLE remove_archive_task_entry_sequence (seq INTEGER NOT NULL) STRICT;
INSERT INTO remove_archive_task_entry_sequence SELECT seq FROM sqlite_sequence WHERE name = 'task_entries_previous';
CREATE TABLE task_entries (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL,
  kind TEXT NOT NULL DEFAULT 'note' CHECK (kind IN ('note', 'artifact', 'status', 'assign', 'review', 'execution', 'external', 'tombstone')),
  tag TEXT NOT NULL DEFAULT '' CHECK (tag IN ('', 'brief', 'decision', 'handoff', 'update')),
  actor_kind TEXT NOT NULL DEFAULT 'owner' CHECK (actor_kind IN ('owner', 'bot', 'external_agent', 'system', 'external', 'unknown')),
  actor_bot_id TEXT NOT NULL DEFAULT '',
  actor_execution_id TEXT NOT NULL DEFAULT '',
  trust TEXT NOT NULL DEFAULT 'owner' CHECK (trust IN ('owner', 'agent', 'external')),
  event_id TEXT REFERENCES events(id) ON DELETE SET NULL,
  meta_json TEXT NOT NULL DEFAULT '{}',
  content TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE(task_id, seq)
) STRICT;
INSERT INTO task_entries (
  id, task_id, seq, kind, tag, actor_kind, actor_bot_id, actor_execution_id, trust, event_id, meta_json, content, created_at
)
SELECT id, task_id, seq, kind, tag, actor_kind, actor_bot_id, actor_execution_id, trust, event_id, meta_json, content, created_at
FROM task_entries_previous;
DROP TABLE task_entries_previous;
DELETE FROM sqlite_sequence WHERE name = 'task_entries';
INSERT INTO sqlite_sequence (name, seq)
SELECT 'task_entries', seq FROM remove_archive_task_entry_sequence;
DROP TABLE remove_archive_task_entry_sequence;
CREATE INDEX task_entries_task_seq ON task_entries(task_id, seq);

-- +goose StatementBegin
CREATE TRIGGER task_entries_no_delete BEFORE DELETE ON task_entries
WHEN EXISTS (SELECT 1 FROM tasks WHERE id = OLD.task_id)
BEGIN SELECT RAISE(ABORT, 'retract a Task entry with a tombstone'); END;
-- +goose StatementEnd
-- The source-event foreign key may clear event_id; it does not change provenance.
-- +goose StatementBegin
CREATE TRIGGER task_entries_no_update BEFORE UPDATE ON task_entries
WHEN NEW.id IS NOT OLD.id OR NEW.task_id IS NOT OLD.task_id OR NEW.seq IS NOT OLD.seq
  OR NEW.kind IS NOT OLD.kind OR NEW.tag IS NOT OLD.tag OR NEW.actor_kind IS NOT OLD.actor_kind
  OR NEW.actor_bot_id IS NOT OLD.actor_bot_id OR NEW.actor_execution_id IS NOT OLD.actor_execution_id
  OR NEW.trust IS NOT OLD.trust OR NEW.meta_json IS NOT OLD.meta_json OR NEW.content IS NOT OLD.content
  OR NEW.created_at IS NOT OLD.created_at OR (NEW.event_id IS NOT OLD.event_id AND NEW.event_id IS NOT NULL)
BEGIN SELECT RAISE(ABORT, 'Task entries cannot be changed'); END;
-- +goose StatementEnd

-- +goose Down
CREATE TEMP VIEW remove_archive_down AS SELECT 1 AS v;
-- +goose StatementBegin
CREATE TEMP TRIGGER remove_archive_down_trg INSTEAD OF INSERT ON remove_archive_down
BEGIN SELECT RAISE(ABORT, 'cannot downgrade after archive removal'); END;
-- +goose StatementEnd
INSERT INTO remove_archive_down VALUES (1);
