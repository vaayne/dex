-- +goose Up
-- Never turn a management host into a general execution target. The owner
-- must retire the resources and resolve pending work on the previous build.
CREATE TABLE runner_upgrade_guard (
    blocked INTEGER NOT NULL CONSTRAINT retire_managed_runners_before_upgrade CHECK (blocked = 0)
) STRICT;
INSERT INTO runner_upgrade_guard VALUES (
    EXISTS (SELECT 1 FROM docker_runner_hosts)
    OR EXISTS (SELECT 1 FROM docker_runners)
    OR EXISTS (SELECT 1 FROM task_runner_leases)
    OR EXISTS (SELECT 1 FROM task_ephemeral_configs)
    OR EXISTS (SELECT 1 FROM task_runner_sessions)
    OR EXISTS (SELECT 1 FROM task_runner_collaborators)
    OR EXISTS (SELECT 1 FROM runners WHERE kind = 'e2b')
    OR EXISTS (
        SELECT 1 FROM (
            SELECT id FROM runners
            UNION ALL SELECT runner_id FROM runner_pairing
            UNION ALL SELECT runner_id FROM bots
            UNION ALL SELECT runner_id FROM sessions
            UNION ALL SELECT runner_id FROM automations
        ) WHERE length(id) = 39 AND id GLOB 'docker-*' AND substr(id, 8) NOT GLOB '*[^a-f0-9]*'
    )
    OR EXISTS (SELECT 1 FROM bots WHERE runner_sandbox_id <> '')
    OR EXISTS (SELECT 1 FROM bot_deletions WHERE runner_sandbox_id <> '')
);
DROP TABLE runner_upgrade_guard;
DROP TRIGGER check_task_runner_submission;
DROP TRIGGER check_docker_runner_submission;
DROP TABLE task_runner_sessions;
DROP TABLE task_runner_collaborators;
DROP TABLE task_runner_leases;
DROP TABLE task_ephemeral_configs;
DROP TABLE docker_runners;
DROP TABLE docker_runner_hosts;
ALTER TABLE bots DROP COLUMN runner_sandbox_id;
ALTER TABLE bot_deletions DROP COLUMN runner_sandbox_id;
ALTER TABLE bot_deletions DROP COLUMN runner_id;

-- +goose Down
ALTER TABLE bots ADD COLUMN runner_sandbox_id TEXT NOT NULL DEFAULT '';
ALTER TABLE bot_deletions ADD COLUMN runner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE bot_deletions ADD COLUMN runner_sandbox_id TEXT NOT NULL DEFAULT '';
CREATE TABLE docker_runner_hosts (
    runner_id TEXT PRIMARY KEY REFERENCES runners(id),
    image_id TEXT NOT NULL,
    origin TEXT NOT NULL
);

CREATE TABLE docker_runners (
    runner_id TEXT PRIMARY KEY REFERENCES runners(id),
    host_id TEXT NOT NULL REFERENCES docker_runner_hosts(runner_id),
    marker TEXT NOT NULL UNIQUE,
    container_id TEXT NOT NULL DEFAULT '',
    phase TEXT NOT NULL CHECK (phase IN ('creating', 'ready', 'deleting'))
);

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
