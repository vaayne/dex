-- +goose Up
ALTER TABLE bots ADD COLUMN main_instructions TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN work_instructions TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE bots DROP COLUMN work_instructions;
ALTER TABLE bots DROP COLUMN main_instructions;
