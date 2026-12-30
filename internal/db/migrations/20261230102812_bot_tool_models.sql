-- +goose Up
CREATE TABLE bot_tool_models (
    bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    slot TEXT NOT NULL CHECK (slot IN ('decision', 'image', 'transcription', 'synthesis')),
    provider TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    model_id TEXT NOT NULL,
    capability TEXT NOT NULL,
    revision TEXT NOT NULL,
    PRIMARY KEY (bot_id, slot)
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER rotate_tool_model_revision AFTER UPDATE ON providers
BEGIN
    UPDATE bot_tool_models SET revision = lower(hex(randomblob(16))) WHERE provider = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER rotate_tool_model_revision;
DROP TABLE bot_tool_models;
