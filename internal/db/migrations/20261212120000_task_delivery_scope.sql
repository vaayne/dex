-- +goose Up
-- Delivery state and trusted Source observations.
ALTER TABLE tasks ADD COLUMN responsible_session_id INTEGER REFERENCES sessions(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN generation INTEGER NOT NULL DEFAULT 1;
ALTER TABLE tasks ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0 CHECK (stopped IN (0, 1));
ALTER TABLE tasks ADD COLUMN acceptance_criteria TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN last_milestone_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN next_check_at INTEGER;
ALTER TABLE tasks ADD COLUMN attention_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN acceptance_result TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN scope_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE sessions ADD COLUMN scope_generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_external_runs ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_waits ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_waits ADD COLUMN deadline_at INTEGER;
-- NULL is untrusted; an empty destination can satisfy only a linked Task wait.
ALTER TABLE events ADD COLUMN trusted_bot_id TEXT;
ALTER TABLE monitors ADD COLUMN event_filter TEXT NOT NULL DEFAULT '';
ALTER TABLE task_inputs ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;

-- Access paths for delivery, recovery and notification routing.
CREATE INDEX task_notice_progress ON outbox_messages(topic_key) WHERE status = 'pending' AND rendered_message = '';
CREATE INDEX task_gate_event ON events(namespace, event_type, occurred_at DESC) WHERE trusted_bot_id IS NOT NULL;
CREATE UNIQUE INDEX live_task_responsible_session ON tasks(responsible_session_id)
    WHERE status IN ('backlog', 'ready', 'in_progress', 'in_review') AND responsible_session_id IS NOT NULL;
CREATE INDEX task_due_checks ON tasks(next_check_at) WHERE next_check_at IS NOT NULL;
CREATE INDEX task_scoped_sessions ON sessions(scope_task_id, scope_generation) WHERE scope_task_id IS NOT NULL;
CREATE INDEX task_scoped_inputs ON task_inputs(task_id, generation, submission_id);
CREATE INDEX scoped_task_process_source ON background_commands(source_request_id);
CREATE INDEX scoped_task_monitor_source ON monitors(source_submission_id);
CREATE INDEX task_creation_by_id ON task_tool_operations(json_extract(result, '$.id'))
    WHERE action = 'new' AND json_valid(result);

-- Existing work has no proven scope. The Owner takes over Bot reviews.
UPDATE tasks SET attention_reason = 'legacy_scope_unknown' WHERE status IN ('in_progress', 'in_review');
UPDATE tasks SET reviewer_kind = 'owner' WHERE reviewer_kind = 'bot';
ALTER TABLE tasks DROP COLUMN reviewer_id;

-- +goose Down
-- Restore the old shape, not the discarded Bot reviewer assignments.
ALTER TABLE tasks ADD COLUMN reviewer_id TEXT NOT NULL DEFAULT '';
DROP INDEX task_creation_by_id;
DROP INDEX task_gate_event;
ALTER TABLE monitors DROP COLUMN event_filter;
ALTER TABLE events DROP COLUMN trusted_bot_id;
DROP INDEX task_notice_progress;
DROP INDEX scoped_task_monitor_source;
DROP INDEX scoped_task_process_source;
DROP INDEX task_scoped_inputs;
DROP INDEX task_scoped_sessions;
DROP INDEX task_due_checks;
DROP INDEX live_task_responsible_session;
ALTER TABLE task_inputs DROP COLUMN generation;
ALTER TABLE task_waits DROP COLUMN deadline_at;
ALTER TABLE task_waits DROP COLUMN generation;
ALTER TABLE task_external_runs DROP COLUMN generation;
ALTER TABLE sessions DROP COLUMN scope_generation;
ALTER TABLE sessions DROP COLUMN scope_task_id;
ALTER TABLE tasks DROP COLUMN acceptance_result;
ALTER TABLE tasks DROP COLUMN attention_reason;
ALTER TABLE tasks DROP COLUMN next_check_at;
ALTER TABLE tasks DROP COLUMN last_milestone_at;
ALTER TABLE tasks DROP COLUMN acceptance_criteria;
ALTER TABLE tasks DROP COLUMN stopped;
ALTER TABLE tasks DROP COLUMN generation;
ALTER TABLE tasks DROP COLUMN responsible_session_id;
