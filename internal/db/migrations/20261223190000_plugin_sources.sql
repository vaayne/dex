-- +goose Up
CREATE TABLE plugin_kv (
    plugin_name TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE,
    key TEXT NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    updated_at INTEGER NOT NULL,
    expires_at INTEGER,
    PRIMARY KEY (plugin_name, key)
) STRICT;

ALTER TABLE plugins ADD COLUMN script BLOB;
ALTER TABLE bot_plugin_tools ADD COLUMN grant_token TEXT NOT NULL DEFAULT '';
CREATE TABLE plugin_drafts (
    name TEXT PRIMARY KEY,
    state TEXT NOT NULL
) STRICT;

-- +goose Down
DROP TABLE plugin_drafts;
ALTER TABLE bot_plugin_tools DROP COLUMN grant_token;
ALTER TABLE plugins DROP COLUMN script;
DROP TABLE plugin_kv;
