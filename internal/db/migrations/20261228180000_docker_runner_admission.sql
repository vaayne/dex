-- +goose Up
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

-- +goose Down
DROP TRIGGER check_docker_runner_submission;
