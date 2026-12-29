-- +goose Up
ALTER TABLE task_ephemeral_configs ADD COLUMN host_id TEXT NOT NULL DEFAULT '';

-- +goose StatementBegin
CREATE TRIGGER check_docker_host_submission
AFTER INSERT ON submissions
WHEN NEW.status = 'pending' AND EXISTS (
    SELECT 1 FROM sessions s JOIN bots b ON b.id = s.bot_id
    JOIN docker_runner_hosts h ON h.runner_id = coalesce(nullif(s.runner_id, ''), b.runner_id)
    WHERE s.id = NEW.session_id
)
BEGIN
    SELECT RAISE(ABORT, 'Docker-only management host cannot run ordinary sessions');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER check_docker_host_submission;
ALTER TABLE task_ephemeral_configs DROP COLUMN host_id;
