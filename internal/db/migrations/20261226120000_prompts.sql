-- +goose Up
CREATE TABLE prompts (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE UNIQUE,
    body TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE prompts;
