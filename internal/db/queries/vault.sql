-- name: VaultListEntries :many
SELECT name, ciphertext, updated_at FROM vault_entries WHERE kind = ? AND owner = ? ORDER BY name;

-- name: VaultGetEntry :one
SELECT ciphertext, updated_at FROM vault_entries WHERE kind = ? AND owner = ? AND name = ?;

-- name: VaultUpsertEntry :exec
INSERT INTO vault_entries (kind, owner, name, ciphertext, updated_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (kind, owner, name) DO UPDATE SET ciphertext = excluded.ciphertext, updated_at = excluded.updated_at;

-- name: VaultImportEntry :exec
INSERT INTO vault_entries (kind, owner, name, ciphertext, updated_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (kind, owner, name) DO NOTHING;

-- name: VaultDeleteEntry :execrows
DELETE FROM vault_entries WHERE kind = ? AND owner = ? AND name = ?;

-- name: VaultCountEntries :one
SELECT COUNT(*) FROM vault_entries;

-- name: VaultBumpRevision :exec
UPDATE vault_revision SET rev = rev + 1 WHERE id = 1;

-- name: VaultRevision :one
SELECT rev FROM vault_revision WHERE id = 1;
