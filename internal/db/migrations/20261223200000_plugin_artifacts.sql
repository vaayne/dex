-- +goose Up
ALTER TABLE events ADD COLUMN artifacts TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(artifacts));

CREATE TABLE plugin_artifact_owners (
    plugin_name TEXT PRIMARY KEY REFERENCES plugins(name) ON DELETE CASCADE,
    owner TEXT NOT NULL UNIQUE
) STRICT;

INSERT INTO plugin_artifact_owners (plugin_name, owner)
SELECT name, lower(hex(randomblob(16))) FROM plugins;

-- +goose StatementBegin
CREATE TRIGGER plugin_artifact_owner_after_insert AFTER INSERT ON plugins
BEGIN
    INSERT INTO plugin_artifact_owners (plugin_name, owner)
    VALUES (NEW.name, lower(hex(randomblob(16))));
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER plugin_artifact_owner_after_insert;
DROP TABLE plugin_artifact_owners;
ALTER TABLE events DROP COLUMN artifacts;
