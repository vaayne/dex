-- +goose Up
ALTER TABLE bots ADD COLUMN avatar TEXT NOT NULL DEFAULT '' CHECK (
    avatar = '' OR avatar = 'upload' OR avatar LIKE 'mascot:%'
);
CREATE TABLE bot_avatars (
    bot_id TEXT PRIMARY KEY REFERENCES bots(id) ON DELETE CASCADE,
    content_type TEXT NOT NULL CHECK (content_type IN ('image/png', 'image/jpeg', 'image/webp')),
    data BLOB NOT NULL
);

-- +goose Down
DROP TABLE bot_avatars;
ALTER TABLE bots DROP COLUMN avatar;
