-- +goose Up
ALTER TABLE docker_runners ADD COLUMN idle_stop_minutes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE docker_runners ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '' CHECK (stop_reason IN ('', 'manual', 'idle'));
ALTER TABLE docker_runners ADD COLUMN last_activity_at INTEGER NOT NULL DEFAULT 0;

CREATE TABLE task_docker_provisions (
    task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    mode TEXT NOT NULL CHECK (mode IN ('existing', 'create_docker')),
    host_id TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '',
    cpus REAL NOT NULL DEFAULT 0,
    memory_mb INTEGER NOT NULL DEFAULT 0,
    image_id TEXT NOT NULL DEFAULT '',
    repo_url TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    workdir TEXT NOT NULL DEFAULT '',
    idle_stop_minutes INTEGER NOT NULL DEFAULT 30,
    runner_id TEXT,
    provisioned_at INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE UNIQUE INDEX idx_task_docker_provisions_runner_id
ON task_docker_provisions(runner_id)
WHERE mode = 'create_docker' AND runner_id IS NOT NULL;

CREATE TABLE task_runner_collaborators (
    task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (task_id, bot_id)
) STRICT;

CREATE TABLE task_runner_sessions (
    task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    generation INTEGER NOT NULL,
    session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    revoked_at INTEGER,
    PRIMARY KEY (task_id, generation, session_id)
) STRICT;

-- +goose Down
DROP TABLE task_runner_sessions;
DROP TABLE task_runner_collaborators;
DROP TABLE task_docker_provisions;
ALTER TABLE docker_runners DROP COLUMN last_activity_at;
ALTER TABLE docker_runners DROP COLUMN stop_reason;
ALTER TABLE docker_runners DROP COLUMN idle_stop_minutes;
