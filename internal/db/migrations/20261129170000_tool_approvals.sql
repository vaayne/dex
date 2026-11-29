-- +goose Up
-- A tool approval Question binds one tool call: the tool name, the digest of its effective
-- arguments, the plugin state of a plugin tool, and usedBy, the operation key of the one call that
-- used the approval. No approval table: the Question status and its answer input decide its life.
ALTER TABLE questions ADD COLUMN approval TEXT CHECK (approval IS NULL OR json_valid(approval));

-- +goose Down
-- Older builds do not know tool Questions, so close the ones that wait.
UPDATE questions SET status = 'dismissed', settled_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE action = 'tool' AND status IN ('open', 'answered');
ALTER TABLE questions DROP COLUMN approval;
