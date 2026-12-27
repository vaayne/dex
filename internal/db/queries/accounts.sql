-- name: LegacyAccessAllowed :one
SELECT EXISTS(SELECT 1 FROM users WHERE id='owner' AND role='admin' AND disabled_at IS NULL)
    AND NOT EXISTS(SELECT 1 FROM users WHERE id<>'owner');

-- name: AuthenticateUser :one
SELECT u.id, u.name, u.role, u.default_bot_id FROM user_tokens t
JOIN users u ON u.id=t.user_id
WHERE t.digest=? AND t.revoked_at IS NULL AND u.disabled_at IS NULL;

-- name: GrantResource :execrows
INSERT INTO resource_grants(kind,resource_id,user_id,granted_by,created_at)
SELECT @kind,@resource_id,@user_id,@actor_id,@now
WHERE EXISTS (SELECT 1 FROM users WHERE users.id=@actor_id AND role='admin' AND disabled_at IS NULL)
AND EXISTS (SELECT 1 FROM users WHERE id=@user_id AND disabled_at IS NULL)
AND CASE @kind
    WHEN 'bot' THEN EXISTS (SELECT 1 FROM bots WHERE id=@resource_id AND owner_id<>@user_id
        AND shareable=1 AND deleted_at IS NULL)
    WHEN 'provider' THEN EXISTS (SELECT 1 FROM providers WHERE id=@resource_id AND owner_id<>@user_id
        AND shareable=1 AND api IN ('openai-completions','openai-responses','anthropic-messages'))
    WHEN 'runner' THEN EXISTS (SELECT 1 FROM runners WHERE id=@resource_id AND owner_id<>@user_id
        AND shareable=1 AND kind='runner' AND cleanup_required=0)
END
ON CONFLICT DO NOTHING;

-- name: RevokeResource :execrows
UPDATE resource_grants SET revoked_at=@now
WHERE kind=@kind AND resource_id=@resource_id AND user_id=@user_id AND revoked_at IS NULL
AND EXISTS (SELECT 1 FROM users WHERE users.id=@actor_id AND role='admin' AND disabled_at IS NULL);

-- name: RecordAccessChange :exec
INSERT INTO audit_events(actor_id,user_id,action,kind,resource_id,created_at)
VALUES (?,?,?,?,?,?);

-- name: EnsureWorkspace :exec
INSERT INTO bot_workspaces(user_id,bot_id,runtime_id) VALUES (?,?,?)
ON CONFLICT(user_id,bot_id) DO NOTHING;

-- name: QuarantineRunner :exec
UPDATE runners SET cleanup_required=1 WHERE id=?;

-- name: HistoryWorkspace :one
SELECT w.runtime_id FROM bot_workspaces w JOIN users u ON u.id=w.user_id
WHERE w.user_id=? AND w.bot_id=? AND u.disabled_at IS NULL;

-- name: ExecutionWorkspace :one
SELECT w.runtime_id FROM bot_workspaces w JOIN users u ON u.id=w.user_id JOIN bots b ON b.id=w.bot_id
WHERE w.user_id=? AND w.bot_id=? AND u.disabled_at IS NULL AND b.deleted_at IS NULL
AND (b.owner_id=u.id OR (b.shareable=1 AND EXISTS (
    SELECT 1 FROM resource_grants g WHERE g.kind='bot' AND g.resource_id=b.id AND g.user_id=u.id AND g.revoked_at IS NULL)));

-- name: ExecutionRunner :one
SELECT r.id FROM runners r JOIN users u ON u.id=@user_id AND u.disabled_at IS NULL
LEFT JOIN resource_grants g ON g.kind='runner' AND g.resource_id=r.id AND g.revoked_at IS NULL
WHERE r.id=@runner_id AND r.cleanup_required=0 AND
((g.id IS NULL AND r.owner_id=u.id) OR (r.kind='runner' AND g.user_id=u.id AND r.shareable=1));

-- name: HTTPAccount :one
SELECT p.id,p.api,p.base_url,p.api_key FROM providers p JOIN users u ON u.id=@user_id AND u.disabled_at IS NULL
JOIN bot_workspaces w ON w.user_id=u.id AND w.runtime_id=@runtime_id
JOIN bots b ON b.id=w.bot_id AND b.deleted_at IS NULL
WHERE (b.owner_id=u.id OR (b.shareable=1 AND EXISTS (
    SELECT 1 FROM resource_grants g WHERE g.kind='bot' AND g.resource_id=b.id AND g.user_id=u.id AND g.revoked_at IS NULL)))
AND p.id=@provider_id AND p.api IN ('openai-completions','openai-responses','anthropic-messages')
AND (p.owner_id=u.id OR (p.shareable=1 AND EXISTS (
    SELECT 1 FROM resource_grants g WHERE g.kind='provider' AND g.resource_id=p.id AND g.user_id=u.id AND g.revoked_at IS NULL)));

-- name: CreateAccount :execrows
INSERT INTO users(id,name,role,default_bot_id,created_at)
SELECT @id,@name,@role,@bot_id,@now
WHERE EXISTS (SELECT 1 FROM users WHERE users.id=@actor_id AND role='admin' AND disabled_at IS NULL);

-- name: CreatePersonalBot :exec
INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at)
VALUES (?,?,'','',?,?);

-- name: StoreUserToken :exec
INSERT INTO user_tokens(digest,user_id,created_at) VALUES (?,?,?);

-- name: PersonalSession :one
SELECT * FROM sessions WHERE user_id=? AND bot_id=? AND channel_key=?;

-- name: RuntimeSession :one
SELECT s.* FROM sessions s JOIN bot_workspaces w ON w.user_id=s.user_id AND w.bot_id=s.bot_id
WHERE w.runtime_id=? AND s.execution_id=?;

-- name: DirectoryUsers :many
SELECT id,name,role,disabled_at FROM users ORDER BY name;

-- name: DirectoryResources :many
WITH resources AS (
    SELECT 'bot' AS kind,id,name,owner_id FROM bots WHERE shareable=1 AND deleted_at IS NULL
    UNION ALL SELECT 'provider',id,name,owner_id FROM providers WHERE shareable=1
        AND api IN ('openai-completions','openai-responses','anthropic-messages')
    UNION ALL SELECT 'runner',id,name,owner_id FROM runners WHERE shareable=1 AND kind='runner' AND cleanup_required=0
)
SELECT r.kind,r.id,r.name,r.owner_id,g.user_id FROM resources r
LEFT JOIN resource_grants g ON g.kind=r.kind AND g.resource_id=r.id AND g.revoked_at IS NULL
ORDER BY r.kind,r.name,r.id;

-- name: ChatProviders :many
SELECT p.id,p.name,p.api,p.base_url,p.models FROM providers p JOIN users u ON u.id=@user_id AND u.disabled_at IS NULL
WHERE p.models<>'' AND p.api IN ('openai-completions','openai-responses','anthropic-messages')
AND (p.owner_id=u.id OR (p.shareable=1 AND EXISTS (
    SELECT 1 FROM resource_grants g WHERE g.kind='provider' AND g.resource_id=p.id AND g.user_id=u.id AND g.revoked_at IS NULL)));

-- name: EnsurePersonalMain :one
INSERT INTO sessions(id,user_id,bot_id,channel_key,created_at)
VALUES ((SELECT last_id+1 FROM session_id_watermark WHERE id=1),?,?,'main',?)
ON CONFLICT(user_id,bot_id,channel_key) DO UPDATE SET bot_id=excluded.bot_id
RETURNING *;
