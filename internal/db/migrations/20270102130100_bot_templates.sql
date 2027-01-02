-- +goose Up
DROP VIEW active_profiles;

ALTER TABLE bots ADD COLUMN template_id TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN template_version INTEGER NOT NULL DEFAULT 0 CHECK (template_version >= 0);
ALTER TABLE bots ADD COLUMN template_hash TEXT NOT NULL DEFAULT '';

ALTER TABLE execution_profiles ADD COLUMN template_id TEXT NOT NULL DEFAULT '';
ALTER TABLE execution_profiles ADD COLUMN template_version INTEGER NOT NULL DEFAULT 0 CHECK (template_version >= 0);
ALTER TABLE execution_profiles ADD COLUMN template_hash TEXT NOT NULL DEFAULT '';

CREATE VIEW active_profiles AS
SELECT * FROM bots UNION ALL
SELECT e.* FROM execution_profiles e JOIN project_storage r ON r.storage_key = e.id;

-- +goose Down
DROP VIEW active_profiles;

ALTER TABLE execution_profiles DROP COLUMN template_hash;
ALTER TABLE execution_profiles DROP COLUMN template_version;
ALTER TABLE execution_profiles DROP COLUMN template_id;

ALTER TABLE bots DROP COLUMN template_hash;
ALTER TABLE bots DROP COLUMN template_version;
ALTER TABLE bots DROP COLUMN template_id;

CREATE VIEW active_profiles AS
SELECT * FROM bots UNION ALL
SELECT e.* FROM execution_profiles e JOIN project_storage r ON r.storage_key = e.id;
