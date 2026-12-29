-- +goose NO TRANSACTION
-- +goose Up
-- SQLite requires foreign keys off outside the transaction to replace the inline unique constraint without cascading deletes.
CREATE TEMP TABLE IF NOT EXISTS session_migration_guard (violations INTEGER CHECK(violations=0)) STRICT;
INSERT INTO session_migration_guard SELECT count(*) FROM users WHERE id<>'owner';
PRAGMA foreign_keys=OFF;
BEGIN IMMEDIATE;
CREATE TABLE sessions_copy (
    id INTEGER PRIMARY KEY,
    bot_id TEXT NOT NULL REFERENCES "bots" (id),
    channel_key TEXT NOT NULL,
    execution_id INTEGER,
    created_at INTEGER NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    model_provider TEXT NOT NULL DEFAULT '',
    model_id TEXT NOT NULL DEFAULT '',
    thinking_level TEXT NOT NULL DEFAULT '' CHECK (
    thinking_level IN ('', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max')
    ),
    abort_pending INTEGER NOT NULL DEFAULT 0 CHECK (abort_pending IN (0, 1)),
    cwd TEXT NOT NULL DEFAULT '',
    forked_from INTEGER,
    parent_id INTEGER REFERENCES sessions_copy (id),
    runner_id TEXT NOT NULL DEFAULT '',
    seen_at INTEGER NOT NULL DEFAULT 0,
    user_id TEXT NOT NULL DEFAULT 'owner' REFERENCES users(id),
    UNIQUE (user_id, bot_id, channel_key)
) STRICT;
INSERT INTO sessions_copy (id, bot_id, channel_key, execution_id, created_at, title, model_provider, model_id, thinking_level, abort_pending, cwd,
    forked_from,
    parent_id,
    runner_id,
    seen_at)
SELECT id, bot_id, channel_key, execution_id, created_at, title, model_provider, model_id, thinking_level, abort_pending, cwd,
    forked_from,
    parent_id,
    runner_id,
    seen_at FROM sessions;
DROP TRIGGER check_docker_runner_submission;
DROP TRIGGER check_task_runner_submission;
DROP TABLE sessions;
ALTER TABLE sessions_copy RENAME TO sessions;
-- +goose StatementBegin
CREATE TRIGGER check_docker_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    LEFT JOIN docker_runners d ON d.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND (
        d.phase <> 'ready'
        OR (d.runner_id IS NULL
            AND length(coalesce(nullif(s.runner_id, ''), b.runner_id)) = 39
            AND coalesce(nullif(s.runner_id, ''), b.runner_id) GLOB 'docker-*'
            AND substr(coalesce(nullif(s.runner_id, ''), b.runner_id), 8) NOT GLOB '*[^a-f0-9]*')
    )
)
BEGIN
    SELECT RAISE(ABORT, 'managed Docker Runner is unavailable');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER check_task_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    JOIN task_runner_leases l ON l.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND NOT EXISTS (
        SELECT 1 FROM tasks t JOIN task_runner_sessions g
            ON g.task_id = t.id AND g.generation = t.generation
        WHERE t.id = l.task_id AND t.generation = l.generation
          AND t.status IN ('in_progress', 'in_review') AND t.responsible_session_id IS NOT NULL
          AND g.session_id = s.id AND g.bot_id = s.bot_id AND s.runner_id = l.runner_id
          AND (t.assignee_bot_id = s.bot_id OR EXISTS (
              SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = s.bot_id
          ))
    )
)
BEGIN
    SELECT RAISE(ABORT, 'Task Runner Session is not authorized');
END;
-- +goose StatementEnd
CREATE INDEX sessions_parent ON sessions (parent_id) WHERE parent_id IS NOT NULL;
CREATE UNIQUE INDEX sessions_native ON sessions (user_id, bot_id, execution_id) WHERE execution_id IS NOT NULL;
CREATE UNIQUE INDEX sessions_event_source ON sessions(user_id, channel_key) WHERE channel_key GLOB 'event:*';
-- +goose StatementBegin
CREATE TRIGGER guard_session_id_watermark BEFORE INSERT ON sessions
WHEN NEW.id <= (SELECT last_id FROM session_id_watermark WHERE id = 1)
BEGIN SELECT RAISE(ABORT, 'session id must exceed watermark'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER advance_session_id_watermark AFTER INSERT ON sessions
BEGIN UPDATE session_id_watermark SET last_id = max(last_id, NEW.id) WHERE id = 1; END;
-- +goose StatementEnd
INSERT INTO session_migration_guard SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE session_migration_guard;
COMMIT;
PRAGMA foreign_keys=ON;

-- +goose Down
CREATE TEMP TABLE IF NOT EXISTS session_migration_guard (violations INTEGER CHECK(violations=0)) STRICT;
INSERT INTO session_migration_guard SELECT count(*) FROM users WHERE id<>'owner';
PRAGMA foreign_keys=OFF;
BEGIN IMMEDIATE;
CREATE TABLE sessions_copy (
    id INTEGER PRIMARY KEY,
    bot_id TEXT NOT NULL REFERENCES "bots" (id),
    channel_key TEXT NOT NULL,
    execution_id INTEGER,
    created_at INTEGER NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    model_provider TEXT NOT NULL DEFAULT '',
    model_id TEXT NOT NULL DEFAULT '',
    thinking_level TEXT NOT NULL DEFAULT '' CHECK (
    thinking_level IN ('', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max')
    ),
    abort_pending INTEGER NOT NULL DEFAULT 0 CHECK (abort_pending IN (0, 1)),
    cwd TEXT NOT NULL DEFAULT '',
    forked_from INTEGER,
    parent_id INTEGER REFERENCES sessions_copy (id),
    runner_id TEXT NOT NULL DEFAULT '',
    seen_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE (bot_id, channel_key)
) STRICT;
INSERT INTO sessions_copy (id, bot_id, channel_key, execution_id, created_at, title, model_provider, model_id, thinking_level, abort_pending, cwd,
    forked_from,
    parent_id,
    runner_id,
    seen_at)
SELECT id, bot_id, channel_key, execution_id, created_at, title, model_provider, model_id, thinking_level, abort_pending, cwd,
    forked_from,
    parent_id,
    runner_id,
    seen_at FROM sessions;
DROP TRIGGER check_docker_runner_submission;
DROP TRIGGER check_task_runner_submission;
DROP TABLE sessions;
ALTER TABLE sessions_copy RENAME TO sessions;
-- +goose StatementBegin
CREATE TRIGGER check_docker_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    LEFT JOIN docker_runners d ON d.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND (
        d.phase <> 'ready'
        OR (d.runner_id IS NULL
            AND length(coalesce(nullif(s.runner_id, ''), b.runner_id)) = 39
            AND coalesce(nullif(s.runner_id, ''), b.runner_id) GLOB 'docker-*'
            AND substr(coalesce(nullif(s.runner_id, ''), b.runner_id), 8) NOT GLOB '*[^a-f0-9]*')
    )
)
BEGIN
    SELECT RAISE(ABORT, 'managed Docker Runner is unavailable');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER check_task_runner_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    JOIN task_runner_leases l ON l.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id AND NOT EXISTS (
        SELECT 1 FROM tasks t JOIN task_runner_sessions g
            ON g.task_id = t.id AND g.generation = t.generation
        WHERE t.id = l.task_id AND t.generation = l.generation
          AND t.status IN ('in_progress', 'in_review') AND t.responsible_session_id IS NOT NULL
          AND g.session_id = s.id AND g.bot_id = s.bot_id AND s.runner_id = l.runner_id
          AND (t.assignee_bot_id = s.bot_id OR EXISTS (
              SELECT 1 FROM task_runner_collaborators c WHERE c.task_id = t.id AND c.bot_id = s.bot_id
          ))
    )
)
BEGIN
    SELECT RAISE(ABORT, 'Task Runner Session is not authorized');
END;
-- +goose StatementEnd
CREATE INDEX sessions_parent ON sessions (parent_id) WHERE parent_id IS NOT NULL;
CREATE UNIQUE INDEX sessions_native ON sessions (bot_id, execution_id) WHERE execution_id IS NOT NULL;
CREATE UNIQUE INDEX sessions_event_source ON sessions(channel_key) WHERE channel_key GLOB 'event:*';
-- +goose StatementBegin
CREATE TRIGGER guard_session_id_watermark BEFORE INSERT ON sessions
WHEN NEW.id <= (SELECT last_id FROM session_id_watermark WHERE id = 1)
BEGIN SELECT RAISE(ABORT, 'session id must exceed watermark'); END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER advance_session_id_watermark AFTER INSERT ON sessions
BEGIN UPDATE session_id_watermark SET last_id = max(last_id, NEW.id) WHERE id = 1; END;
-- +goose StatementEnd
INSERT INTO session_migration_guard SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE session_migration_guard;
COMMIT;
PRAGMA foreign_keys=ON;
