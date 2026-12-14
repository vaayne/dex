-- +goose Up
-- A notice file is a copy of one Artifact Version. The source lets a reader find that Version.
ALTER TABLE outbox_files ADD COLUMN artifact_id TEXT;
ALTER TABLE outbox_files ADD COLUMN artifact_version INTEGER;

-- +goose Down
ALTER TABLE outbox_files DROP COLUMN artifact_version;
ALTER TABLE outbox_files DROP COLUMN artifact_id;
