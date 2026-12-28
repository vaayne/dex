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
DROP TABLE sessions;
ALTER TABLE sessions_copy RENAME TO sessions;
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
DROP TABLE sessions;
ALTER TABLE sessions_copy RENAME TO sessions;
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
