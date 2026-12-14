-- +goose Up
-- A queued action of a Session. The tool that queues it returns at once; admission applies it
-- after the Session settles its current turn, so a Session can act on itself.
CREATE TABLE session_actions (
    key TEXT PRIMARY KEY,
    session_id INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    action TEXT NOT NULL,
    args TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX session_actions_session ON session_actions (session_id, created_at);

-- +goose Down
DROP TABLE session_actions;
