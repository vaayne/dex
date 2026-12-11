-- +goose Up
ALTER TABLE system_settings ADD COLUMN context_window INTEGER CHECK (context_window > 0);
ALTER TABLE bots ADD COLUMN context_window INTEGER CHECK (context_window > 0);

-- +goose Down
ALTER TABLE bots DROP COLUMN context_window;
ALTER TABLE system_settings DROP COLUMN context_window;
