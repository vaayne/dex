-- +goose Up
CREATE TABLE agy_web_dispatches (
    request_id TEXT PRIMARY KEY NOT NULL REFERENCES submissions(id),
    turn_id TEXT NOT NULL UNIQUE REFERENCES submissions(id),
    requested_cwd TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE agy_web_dispatches;
