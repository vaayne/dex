-- +goose Up
CREATE TABLE task_ephemeral_configs (
    task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    workdir TEXT NOT NULL DEFAULT '/home/dex/workspace'
        CHECK (substr(workdir, 1, 1) = '/' AND instr(workdir, char(0)) = 0 AND instr(workdir || '/', '/../') = 0),
    pending_wake_entry_id INTEGER REFERENCES task_entries(id) ON DELETE SET NULL
) STRICT;

CREATE TABLE task_runner_leases (
    runner_id TEXT PRIMARY KEY REFERENCES runners(id) ON DELETE CASCADE,
    task_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    review_deadline INTEGER,
    UNIQUE (task_id, generation)
) STRICT;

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
    PRIMARY KEY (task_id, generation, session_id)
) STRICT;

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

-- +goose Down
DROP TRIGGER check_task_runner_submission;
DROP TABLE task_runner_sessions;
DROP TABLE task_runner_collaborators;
DROP TABLE task_runner_leases;
DROP TABLE task_ephemeral_configs;
