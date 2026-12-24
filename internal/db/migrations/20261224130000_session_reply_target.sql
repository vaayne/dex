-- +goose Up
ALTER TABLE submissions ADD COLUMN session_sender_id INTEGER REFERENCES sessions(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE submissions DROP COLUMN session_sender_id;
