-- +goose Up
ALTER TABLE monitors ADD COLUMN check_vault INTEGER NOT NULL DEFAULT 0 CHECK (check_vault IN (0, 1));

-- +goose Down
ALTER TABLE monitors DROP COLUMN check_vault;
