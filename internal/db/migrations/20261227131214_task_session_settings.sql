-- +goose Up
CREATE TABLE task_session_settings (
    task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    model_id TEXT NOT NULL,
    thinking_level TEXT NOT NULL,
    runner_id TEXT NOT NULL,
    cwd TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE task_session_settings;
