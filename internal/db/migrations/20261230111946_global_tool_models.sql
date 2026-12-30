-- +goose Up
DROP TRIGGER rotate_tool_model_revision;
ALTER TABLE bot_tool_models RENAME TO previous_tool_models;
CREATE TABLE bot_tool_models (
    -- The empty scope holds global defaults. A Bot row can opt out or inherit.
    bot_id TEXT NOT NULL,
    slot TEXT NOT NULL CHECK (slot IN ('decision', 'image', 'transcription', 'synthesis')),
    provider TEXT NOT NULL,
    model_id TEXT NOT NULL,
    capability TEXT NOT NULL,
    revision TEXT NOT NULL,
    PRIMARY KEY (bot_id, slot)
) STRICT;

INSERT INTO bot_tool_models SELECT * FROM previous_tool_models;
DROP TABLE previous_tool_models;

-- Keep prior grants. Each unconfigured slot on an existing Bot requires opt-in.
INSERT OR IGNORE INTO bot_tool_models (bot_id, slot, provider, model_id, capability, revision)
SELECT bots.id, slots.slot, '', '', 'off', lower(hex(randomblob(16)))
FROM bots CROSS JOIN (
    SELECT 'decision' AS slot UNION ALL SELECT 'image'
    UNION ALL SELECT 'transcription' UNION ALL SELECT 'synthesis'
) AS slots;

-- +goose StatementBegin
CREATE TRIGGER rotate_tool_model_revision AFTER UPDATE ON providers
BEGIN
    UPDATE bot_tool_models SET revision = lower(hex(randomblob(16))) WHERE provider = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER remove_bot_tool_models AFTER DELETE ON bots
BEGIN
    DELETE FROM bot_tool_models WHERE bot_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER disable_deleted_tool_provider AFTER DELETE ON providers
BEGIN
    UPDATE bot_tool_models SET provider = '', model_id = '', capability = 'off',
        revision = lower(hex(randomblob(16))) WHERE provider = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER disable_deleted_tool_provider;
DROP TRIGGER remove_bot_tool_models;
DROP TRIGGER rotate_tool_model_revision;
ALTER TABLE bot_tool_models RENAME TO global_tool_models;
CREATE TABLE bot_tool_models (
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    slot TEXT NOT NULL CHECK (slot IN ('decision', 'image', 'transcription', 'synthesis')),
    provider TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    model_id TEXT NOT NULL,
    capability TEXT NOT NULL,
    revision TEXT NOT NULL,
    PRIMARY KEY (bot_id, slot)
) STRICT;

INSERT INTO bot_tool_models SELECT * FROM global_tool_models
WHERE bot_id <> '' AND provider <> '';
DROP TABLE global_tool_models;

-- +goose StatementBegin
CREATE TRIGGER rotate_tool_model_revision AFTER UPDATE ON providers
BEGIN
    UPDATE bot_tool_models SET revision = lower(hex(randomblob(16))) WHERE provider = NEW.id;
END;
-- +goose StatementEnd
