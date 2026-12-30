-- +goose Up
-- Cover last-settlement summary and owner-message lookups without reading full submission payloads.
CREATE INDEX submissions_session_settled_summary
ON submissions (session_id, settled_at, source, status, reason)
WHERE status <> 'pending';

CREATE INDEX submissions_session_web_user
ON submissions (session_id)
WHERE source = 'user' AND origin = 'web';

-- +goose Down
DROP INDEX submissions_session_web_user;
DROP INDEX submissions_session_settled_summary;
