-- +goose Up
ALTER TABLE providers ADD COLUMN args TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN auto_approve INTEGER NOT NULL DEFAULT 0 CHECK (auto_approve IN (0, 1));

-- +goose Down
ALTER TABLE providers DROP COLUMN auto_approve;
ALTER TABLE providers DROP COLUMN args;
