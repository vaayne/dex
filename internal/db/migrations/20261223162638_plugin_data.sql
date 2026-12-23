-- +goose Up
CREATE TABLE plugin_kv (
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    key TEXT NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    updated_at INTEGER NOT NULL,
    expires_at INTEGER,
    PRIMARY KEY (plugin_name, key)
) STRICT;

-- +goose Down
DROP TABLE plugin_kv;
