-- name: ListPrompts :many
SELECT id, name FROM prompts ORDER BY name;

-- name: GetPrompt :one
SELECT * FROM prompts WHERE id = ?;

-- name: CreatePrompt :one
INSERT INTO prompts (id, name, body) VALUES (?, ?, ?) RETURNING *;

-- name: UpdatePrompt :one
UPDATE prompts SET name = ?, body = ? WHERE id = ? RETURNING *;

-- name: DeletePrompt :execrows
DELETE FROM prompts WHERE id = ?;
