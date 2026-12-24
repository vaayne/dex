-- name: PluginDataInstalled :one
SELECT 1 FROM plugins WHERE name = ?;

-- name: GetPluginKV :one
SELECT value FROM plugin_kv
WHERE plugin_name = @plugin_name AND key = @key
  AND (expires_at IS NULL OR expires_at > CAST(@now AS INTEGER));

-- name: ListPluginKV :many
SELECT key, CAST(length(CAST(value AS BLOB)) AS INTEGER) AS size, updated_at, expires_at
FROM plugin_kv
WHERE plugin_name = @plugin_name
  AND (expires_at IS NULL OR expires_at > CAST(@now AS INTEGER))
  AND substr(key, 1, length(CAST(@prefix AS TEXT))) = CAST(@prefix AS TEXT)
ORDER BY key;

-- name: DeleteExpiredPluginKV :exec
DELETE FROM plugin_kv WHERE plugin_name = @plugin_name AND expires_at <= CAST(@now AS INTEGER);

-- name: SetPluginKV :execrows
-- Other entries consume capacity. Replacing a key only counts its new value.
INSERT INTO plugin_kv (plugin_name, key, value, updated_at, expires_at)
SELECT @plugin_name, @key, @value, @updated_at, sqlc.narg(expires_at)
WHERE (
    SELECT count(*) < CAST(@max_entries AS INTEGER)
       AND coalesce(sum(length(CAST(value AS BLOB))), 0)
           + length(CAST(@value AS BLOB)) <= CAST(@max_bytes AS INTEGER)
    FROM plugin_kv WHERE plugin_name = @plugin_name AND key <> @key
)
ON CONFLICT (plugin_name, key) DO UPDATE SET value = excluded.value,
    updated_at = excluded.updated_at, expires_at = excluded.expires_at;

-- name: DeletePluginKV :exec
DELETE FROM plugin_kv WHERE plugin_name = ? AND key = ?;
