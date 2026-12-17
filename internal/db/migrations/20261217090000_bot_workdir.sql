-- +goose Up
ALTER TABLE bots ADD COLUMN cwd TEXT NOT NULL DEFAULT '';
ALTER TABLE bots RENAME COLUMN thinking_level TO old_level;
ALTER TABLE bots ADD COLUMN thinking_level TEXT NOT NULL DEFAULT '' CHECK (
    thinking_level IN ('', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max')
);
UPDATE bots SET thinking_level = old_level;
ALTER TABLE bots DROP COLUMN old_level;

-- +goose Down
ALTER TABLE bots RENAME COLUMN thinking_level TO old_level;
ALTER TABLE bots ADD COLUMN thinking_level TEXT NOT NULL DEFAULT 'off' CHECK (
    thinking_level IN ('off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max')
);
UPDATE bots SET thinking_level = old_level WHERE old_level <> '';
ALTER TABLE bots DROP COLUMN old_level;
ALTER TABLE bots DROP COLUMN cwd;
