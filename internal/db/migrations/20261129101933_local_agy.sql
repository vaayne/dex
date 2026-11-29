-- +goose Up
ALTER TABLE system_settings ADD COLUMN local_agy_enabled INTEGER NOT NULL DEFAULT 0 CHECK (local_agy_enabled IN (0, 1));
ALTER TABLE sessions ADD COLUMN runtime TEXT NOT NULL DEFAULT '' CHECK (runtime IN ('', 'agy'));

CREATE TABLE agy_bindings (
    session_id INTEGER PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    host_key TEXT NOT NULL,
    creation_started INTEGER NOT NULL DEFAULT 0 CHECK (creation_started IN (0, 1)),
    external_id TEXT CHECK (external_id IS NULL OR (creation_started = 1 AND length(external_id) > 0)),
    process_group INTEGER NOT NULL DEFAULT 0 CHECK (process_group BETWEEN 0 AND 2147483647),
    UNIQUE (host_key, external_id)
) STRICT;

CREATE TABLE agy_attempts (
    submission_id TEXT PRIMARY KEY NOT NULL REFERENCES submissions(id) ON DELETE CASCADE,
    answer TEXT,
    failure TEXT,
    CHECK (answer IS NULL OR failure IS NULL)
) STRICT;

-- +goose Down
DROP TABLE agy_attempts;
DROP TABLE agy_bindings;
ALTER TABLE sessions DROP COLUMN runtime;
ALTER TABLE system_settings DROP COLUMN local_agy_enabled;
