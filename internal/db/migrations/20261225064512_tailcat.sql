-- +goose Up
CREATE TABLE tailcat_server (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  identity TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE tailcat_server;
