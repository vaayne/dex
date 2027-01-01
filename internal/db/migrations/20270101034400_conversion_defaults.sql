-- +goose Up
-- NULL means that startup has not evaluated this conversion yet.
ALTER TABLE project_conversions ADD COLUMN instructions_owned INTEGER CHECK (instructions_owned IN (0,1));
ALTER TABLE project_conversions ADD COLUMN workdir_result TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE project_conversions DROP COLUMN workdir_result;
ALTER TABLE project_conversions DROP COLUMN instructions_owned;
