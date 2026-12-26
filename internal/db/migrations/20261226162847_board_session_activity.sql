-- +goose Up
-- The latest creation can differ from the last settlement.
CREATE INDEX submissions_session_created ON submissions (session_id, created_at);
CREATE INDEX submissions_pending_session ON submissions (session_id, admitted_at) WHERE status = 'pending';
CREATE INDEX questions_current ON questions (session_id) WHERE status IN ('open', 'answered');

-- +goose Down
DROP INDEX questions_current;
DROP INDEX submissions_pending_session;
DROP INDEX submissions_session_created;
