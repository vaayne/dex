-- +goose Up
-- 1. One row per Monitor. A command is a Monitor of kind command: it starts at once and its row
-- carries the process state, so background_commands disappears. A timer is a Monitor of kind
-- timer; it may carry a command that runs on its schedule, which the old `check` did. A trusted
-- Source condition is a timer of kind event.
--
-- SQLite cannot widen the state CHECK of an existing table, so this rebuilds monitors.
CREATE TABLE monitors_new (
    id TEXT PRIMARY KEY,
    operation_key TEXT NOT NULL UNIQUE,
    bot_id TEXT NOT NULL REFERENCES bots (id),
    session_id INTEGER NOT NULL REFERENCES sessions (id),
    root_request_id TEXT NOT NULL REFERENCES submissions (id),
    source_submission_id TEXT NOT NULL REFERENCES submissions (id),
    chain_depth INTEGER NOT NULL CHECK (chain_depth >= 0 AND chain_depth <= 6),
    due_at INTEGER NOT NULL,
    time_zone TEXT NOT NULL DEFAULT 'UTC',
    prompt TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'scheduled' CHECK (state IN (
        'scheduled', 'fired', 'cancelled', 'expired',
        'starting', 'running', 'exited', 'stopped', 'timed_out', 'unknown')),
    fire_submission_id TEXT UNIQUE,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    -- The command of a schedule, or of the process of a command Monitor.
    command TEXT NOT NULL DEFAULT '',
    interval_seconds INTEGER NOT NULL DEFAULT 0 CHECK (interval_seconds = 0 OR interval_seconds BETWEEN 60 AND 604800),
    max_runs INTEGER NOT NULL DEFAULT 1 CHECK (max_runs BETWEEN 1 AND 100),
    runs INTEGER NOT NULL DEFAULT 0 CHECK (runs BETWEEN 0 AND max_runs),
    expires_at INTEGER NOT NULL DEFAULT 0,
    target_execution_id INTEGER NOT NULL DEFAULT 0,
    target_runner_id TEXT NOT NULL DEFAULT '',
    target_runner_revision INTEGER NOT NULL DEFAULT 0,
    target_cwd TEXT NOT NULL DEFAULT '',
    output_hash TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    running INTEGER NOT NULL DEFAULT 0 CHECK (running IN (0, 1)),
    check_env TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(check_env) AND json_type(check_env) = 'object'),
    check_vault INTEGER NOT NULL DEFAULT 0 CHECK (check_vault IN (0, 1)),
    event_filter TEXT NOT NULL DEFAULT '',
    -- A command Monitor starts a process that dex supervises; a timer only wakes the Session, and an
    -- event timer waits for a trusted Source condition.
    kind TEXT NOT NULL DEFAULT 'timer' CHECK (kind IN ('timer', 'command', 'event')),
    label TEXT NOT NULL DEFAULT '',
    cwd TEXT NOT NULL DEFAULT '',
    output_path TEXT NOT NULL DEFAULT '',
    pid INTEGER NOT NULL DEFAULT 0,
    pgid INTEGER NOT NULL DEFAULT 0,
    process_started_at INTEGER NOT NULL DEFAULT 0,
    timeout_ms INTEGER,
    exit_status INTEGER,
    reason TEXT NOT NULL DEFAULT '',
    wake TEXT NOT NULL DEFAULT '' CHECK (wake IN ('', 'exit', 'lines', 'none')),
    -- Set when the row ends: fired, cancelled or expired for a timer, and the end of the process
    -- for a command.
    ended_at INTEGER
) STRICT;

INSERT INTO monitors_new (
    id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth,
    due_at, time_zone, prompt, state, fire_submission_id, created_at, updated_at, command,
    interval_seconds, max_runs, runs, expires_at, target_execution_id, target_runner_id,
    target_runner_revision, target_cwd, output_hash, outcome, running, check_env, check_vault,
    event_filter, kind, ended_at
)
SELECT id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth,
    due_at, time_zone, prompt, state, fire_submission_id, created_at, updated_at,
    check_command, interval_seconds, max_runs, runs, expires_at, target_execution_id, target_runner_id,
    target_runner_revision, target_cwd, output_hash, outcome, running, check_env, check_vault,
    event_filter, CASE WHEN event_filter <> '' THEN 'event' ELSE 'timer' END,
    CASE WHEN state IN ('fired', 'cancelled', 'expired') THEN updated_at END
FROM monitors;

-- 2. Every stored command becomes a command Monitor. dex cannot confirm which process of a
-- starting or running row still lives after the restart that runs this migration, so those rows
-- are unknown, as Recover marks them. A command has no prompt, schedule or stored env: it has
-- already started, or it never started.
INSERT INTO monitors_new (
    id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth,
    due_at, time_zone, prompt, state, created_at, updated_at, command, max_runs, runs, output_hash,
    running, kind, label, cwd, output_path, pid, pgid, process_started_at, timeout_ms, exit_status,
    reason, wake, ended_at
)
SELECT b.id, b.call_key, c.bot_id, b.session_id, b.source_request_id, b.source_request_id, 0,
    0, 'UTC', '',
    CASE WHEN b.state IN ('starting', 'running') THEN 'unknown' ELSE b.state END,
    b.process_started_at, coalesce(b.ended_at, b.process_started_at), b.command,
    1, CASE WHEN b.state IN ('exited', 'stopped', 'timed_out') THEN 1 ELSE 0 END, '', 0,
    'command', b.label, b.cwd, b.output_path, b.pid, b.pgid, b.process_started_at,
    b.timeout_ms, b.exit_status, b.reason, b.wake, b.ended_at
FROM background_commands b
JOIN sessions c ON c.id = b.session_id;

DROP TABLE monitors;
ALTER TABLE monitors_new RENAME TO monitors;

CREATE INDEX monitors_due ON monitors (due_at) WHERE state = 'scheduled';
CREATE INDEX monitors_session ON monitors (session_id, created_at DESC);
CREATE INDEX scoped_task_monitor_source ON monitors (source_submission_id);
-- Counts and lists the commands that still run.
CREATE INDEX monitors_running ON monitors (bot_id) WHERE state IN ('starting', 'running');

DROP TABLE background_commands;

-- +goose Down
CREATE TABLE background_commands (
    id TEXT PRIMARY KEY,
    call_key TEXT NOT NULL UNIQUE,
    session_id INTEGER NOT NULL REFERENCES sessions (id),
    source_request_id TEXT NOT NULL REFERENCES submissions (id),
    wake TEXT NOT NULL CHECK (wake IN ('exit', 'lines', 'none')),
    label TEXT NOT NULL,
    command TEXT NOT NULL,
    cwd TEXT NOT NULL,
    output_path TEXT NOT NULL,
    timeout_ms INTEGER,
    pid INTEGER NOT NULL,
    pgid INTEGER NOT NULL,
    process_started_at INTEGER NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('starting', 'running', 'exited', 'stopped', 'timed_out', 'unknown')),
    exit_status INTEGER,
    reason TEXT NOT NULL DEFAULT '',
    ended_at INTEGER
) STRICT;

INSERT INTO background_commands (id, call_key, session_id, source_request_id, wake, label, command,
    cwd, output_path, timeout_ms, pid, pgid, process_started_at, state, exit_status, reason, ended_at)
SELECT id, operation_key, session_id, source_submission_id,
    CASE WHEN wake = '' THEN 'exit' ELSE wake END, label, command, cwd, output_path, timeout_ms,
    pid, pgid, process_started_at, state, exit_status, reason, ended_at
FROM monitors WHERE kind = 'command';

-- A command Monitor has no row in the old monitors table, and its states do not fit the old CHECK.
DELETE FROM monitors WHERE kind = 'command';

CREATE INDEX background_commands_running ON background_commands (state) WHERE state = 'running';
CREATE INDEX background_commands_session ON background_commands (session_id, process_started_at);
CREATE INDEX scoped_task_process_source ON background_commands(source_request_id);

CREATE TABLE monitors_old (
    id TEXT PRIMARY KEY,
    operation_key TEXT NOT NULL UNIQUE,
    bot_id TEXT NOT NULL REFERENCES bots (id),
    session_id INTEGER NOT NULL REFERENCES sessions (id),
    root_request_id TEXT NOT NULL REFERENCES submissions (id),
    source_submission_id TEXT NOT NULL REFERENCES submissions (id),
    chain_depth INTEGER NOT NULL CHECK (chain_depth >= 0 AND chain_depth <= 6),
    due_at INTEGER NOT NULL,
    time_zone TEXT NOT NULL DEFAULT 'UTC',
    prompt TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'scheduled' CHECK (state IN ('scheduled', 'fired', 'cancelled', 'expired')),
    fire_submission_id TEXT UNIQUE,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    check_command TEXT NOT NULL DEFAULT '',
    interval_seconds INTEGER NOT NULL DEFAULT 0 CHECK (interval_seconds = 0 OR interval_seconds BETWEEN 60 AND 604800),
    max_runs INTEGER NOT NULL DEFAULT 1 CHECK (max_runs BETWEEN 1 AND 100),
    runs INTEGER NOT NULL DEFAULT 0 CHECK (runs BETWEEN 0 AND max_runs),
    expires_at INTEGER NOT NULL DEFAULT 0,
    target_execution_id INTEGER NOT NULL DEFAULT 0,
    target_runner_id TEXT NOT NULL DEFAULT '',
    target_runner_revision INTEGER NOT NULL DEFAULT 0,
    target_cwd TEXT NOT NULL DEFAULT '',
    output_hash TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    running INTEGER NOT NULL DEFAULT 0 CHECK (running IN (0, 1)),
    check_env TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(check_env) AND json_type(check_env) = 'object'),
    check_vault INTEGER NOT NULL DEFAULT 0 CHECK (check_vault IN (0, 1)),
    event_filter TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO monitors_old (
    id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth,
    due_at, time_zone, prompt, state, fire_submission_id, created_at, updated_at, check_command,
    interval_seconds, max_runs, runs, expires_at, target_execution_id, target_runner_id,
    target_runner_revision, target_cwd, output_hash, outcome, running, check_env, check_vault,
    event_filter
)
SELECT id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth,
    due_at, time_zone, prompt, state, fire_submission_id, created_at, updated_at, command,
    interval_seconds, max_runs, runs, expires_at, target_execution_id, target_runner_id,
    target_runner_revision, target_cwd, output_hash, outcome, running, check_env, check_vault,
    event_filter
FROM monitors;

DROP TABLE monitors;
ALTER TABLE monitors_old RENAME TO monitors;

CREATE INDEX monitors_due ON monitors (due_at) WHERE state = 'scheduled';
CREATE INDEX monitors_session ON monitors (session_id, created_at DESC);
CREATE INDEX scoped_task_monitor_source ON monitors (source_submission_id);
