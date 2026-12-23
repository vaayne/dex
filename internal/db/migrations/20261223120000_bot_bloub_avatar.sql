-- +goose Up
ALTER TABLE bots RENAME COLUMN avatar TO old_avatar;
ALTER TABLE bots ADD COLUMN avatar TEXT NOT NULL DEFAULT '' CHECK (
    avatar = '' OR avatar = 'upload' OR avatar LIKE 'bloub:%' OR avatar LIKE 'mascot:%'
);
UPDATE bots SET avatar = old_avatar;
ALTER TABLE bots DROP COLUMN old_avatar;

-- +goose Down
ALTER TABLE bots RENAME COLUMN avatar TO old_avatar;
ALTER TABLE bots ADD COLUMN avatar TEXT NOT NULL DEFAULT '' CHECK (
    avatar = '' OR avatar = 'upload' OR avatar LIKE 'mascot:%'
);
UPDATE bots SET avatar = old_avatar WHERE old_avatar = '' OR old_avatar = 'upload' OR old_avatar LIKE 'mascot:%';
ALTER TABLE bots DROP COLUMN old_avatar;
