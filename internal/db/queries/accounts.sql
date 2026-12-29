-- name: SettleUnpinnedInstallationInputs :many
-- A previous build accepted these Web inputs without an execution grant.
-- Dispatched CLI turns already have a separate durable completion path.
UPDATE submissions AS s
SET status='unanswered', answer=NULL, reason=@reason, settled_at=@settled_at
WHERE s.source='user' AND s.origin='web' AND s.status='pending'
    AND NOT EXISTS (SELECT 1 FROM account_web_inputs w WHERE w.submission_id=s.id)
    AND NOT EXISTS (SELECT 1 FROM account_channel_inputs c WHERE c.submission_id=s.id)
    AND NOT EXISTS (SELECT 1 FROM cli_attempts a WHERE a.submission_id=s.id AND a.unsent=0)
RETURNING id;

-- name: UnpinnedInstallationHistory :many
SELECT s.id, s.session_id, s.content, s.attachments, s.created_at,
    c.bot_id, c.execution_id, w.runtime_id
FROM submissions s
JOIN sessions c ON c.id=s.session_id AND c.user_id=s.user_id
JOIN bot_workspaces w ON w.user_id=c.user_id AND w.bot_id=c.bot_id
WHERE s.user_id=@user_id AND s.source='user' AND s.origin='web'
    AND s.status='unanswered' AND s.reason=@reason
    AND NOT EXISTS (SELECT 1 FROM account_web_inputs i WHERE i.submission_id=s.id)
ORDER BY s.created_at, s.rowid;

-- name: EnsureInitialAccountBot :exec
INSERT INTO bots(id,name,model_provider,model_id,created_at)
SELECT 'default','Dex','','',@created_at WHERE NOT EXISTS (SELECT 1 FROM bots WHERE id='default');

-- name: ReadUnlinkedInstallationToken :one
SELECT token FROM access_token WHERE id=1 AND credential_digest IS NULL;

-- name: CanCreateInstallationToken :one
SELECT EXISTS (SELECT 1 FROM users WHERE id='owner' AND role='admin' AND disabled_at IS NULL)
    AND NOT EXISTS (SELECT 1 FROM users WHERE id<>'owner')
    AND NOT EXISTS (SELECT 1 FROM user_tokens WHERE configured=0)
    AND NOT EXISTS (SELECT 1 FROM access_token);

-- name: ImportInstallationToken :exec
INSERT INTO user_tokens(digest,user_id,created_at,auth_epoch)
SELECT @digest,id,@created_at,auth_epoch FROM users
WHERE id='owner' AND role='admin' AND disabled_at IS NULL
ON CONFLICT(digest) DO NOTHING;

-- name: LinkInstallationToken :exec
UPDATE access_token SET credential_digest=@digest WHERE id=1 AND credential_digest IS NULL;

-- name: RevokeOtherConfiguredTokens :exec
UPDATE user_tokens SET revoked_at=@now
WHERE configured=1 AND revoked_at IS NULL AND (sqlc.narg(digest) IS NULL OR digest<>sqlc.narg(digest));

-- name: ImportConfiguredToken :exec
INSERT INTO user_tokens(digest,user_id,created_at,auth_epoch,configured)
SELECT @digest,id,@created_at,auth_epoch,1 FROM users
WHERE id='owner' AND role='admin' AND disabled_at IS NULL
ON CONFLICT(digest) DO NOTHING;

-- name: AuthenticateUser :one
SELECT u.id, u.name, u.role, u.default_bot_id FROM active_account_credentials t
JOIN users u ON u.id=t.user_id
WHERE t.digest=?;

-- name: GrantResource :execrows
INSERT INTO resource_grants(kind,resource_id,user_id,granted_by,created_at)
SELECT @kind,@resource_id,@user_id,@actor_id,@now
WHERE EXISTS (SELECT 1 FROM users WHERE users.id=@actor_id AND role='admin' AND disabled_at IS NULL)
AND EXISTS (SELECT 1 FROM users WHERE id=@user_id AND disabled_at IS NULL)
AND CASE @kind
    WHEN 'bot' THEN EXISTS (SELECT 1 FROM bots WHERE id=@resource_id AND owner_id<>@user_id
        AND shareable=1 AND deleted_at IS NULL)
    WHEN 'provider' THEN EXISTS (SELECT 1 FROM providers WHERE id=@resource_id AND owner_id<>@user_id
        AND session_token='' AND connection IN ('','{}') AND shareable=1 AND api IN ('openai-completions','openai-responses','anthropic-messages'))
    WHEN 'runner' THEN EXISTS (SELECT 1 FROM runners WHERE id=@resource_id AND owner_id<>@user_id
        AND shareable=1 AND kind='runner' AND cleanup_required=0)
        AND NOT EXISTS (SELECT 1 FROM resource_grants WHERE kind='runner'
            AND resource_id=@resource_id AND revoked_at IS NULL)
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

-- name: HistoryWorkspace :one
SELECT w.runtime_id FROM bot_workspaces w JOIN users u ON u.id=w.user_id
WHERE w.user_id=? AND w.bot_id=? AND u.disabled_at IS NULL;

-- name: ExecutionWorkspace :one
SELECT w.runtime_id FROM bot_workspaces w JOIN users u ON u.id=w.user_id JOIN bots b ON b.id=w.bot_id
WHERE w.user_id=? AND w.bot_id=? AND u.disabled_at IS NULL AND b.deleted_at IS NULL
AND (b.owner_id=u.id OR (b.shareable=1 AND EXISTS (
    SELECT 1 FROM resource_grants g WHERE g.kind='bot' AND g.resource_id=b.id AND g.user_id=u.id AND g.revoked_at IS NULL)));

-- name: AccountBotAccess :one
SELECT CAST(json_array(u.auth_epoch, owner.auth_epoch, b.created_at, coalesce(g.id, 0)) AS TEXT)
FROM bot_workspaces w JOIN users u ON u.id=w.user_id AND u.disabled_at IS NULL
JOIN bots b ON b.id=w.bot_id AND b.deleted_at IS NULL
JOIN users owner ON owner.id=b.owner_id AND owner.disabled_at IS NULL
LEFT JOIN resource_grants g ON g.kind='bot' AND g.resource_id=b.id AND g.user_id=u.id AND g.revoked_at IS NULL
WHERE w.user_id=? AND w.runtime_id=?
AND (b.owner_id=u.id OR b.shareable=1 AND g.id IS NOT NULL);

-- name: PersonalMCPAccess :one
SELECT auth_epoch FROM users WHERE id=? AND disabled_at IS NULL;

-- name: ExecutionRunner :one
SELECT r.id FROM runners r JOIN users u ON u.id=@user_id AND u.disabled_at IS NULL
LEFT JOIN resource_grants g ON g.kind='runner' AND g.resource_id=r.id AND g.revoked_at IS NULL
WHERE r.id=@runner_id AND r.cleanup_required=0 AND
((g.id IS NULL AND r.owner_id=u.id) OR (r.kind='runner' AND g.user_id=u.id AND r.shareable=1));

-- name: ChatBackupModel :one
SELECT own.fallback_provider, own.fallback_model_id
FROM users u JOIN bots selected ON selected.id=@bot_id
JOIN bots own ON own.id=CASE WHEN selected.owner_id=u.id THEN selected.id ELSE u.default_bot_id END
AND own.owner_id=u.id AND own.deleted_at IS NULL
WHERE u.id=@user_id;

-- name: HTTPAccount :one
SELECT p.id,p.api,p.base_url,p.api_key,p.models,p.directory_id,p.connection,p.session_token,
    CAST(p.owner_id=u.id AND u.role='admin' AS INTEGER) AS host_network,
    CAST(json_array(p.id,p.created_at,b.created_at,u.auth_epoch,bu.auth_epoch,pu.auth_epoch,coalesce(bg.id,0),coalesce(pg.id,0)) AS TEXT) AS grant_version
FROM providers p
JOIN users u ON u.id=@user_id AND u.disabled_at IS NULL
JOIN bot_workspaces w ON w.user_id=u.id AND w.runtime_id=@runtime_id
JOIN bots b ON b.id=w.bot_id AND b.deleted_at IS NULL
JOIN users bu ON bu.id=b.owner_id AND bu.disabled_at IS NULL
JOIN users pu ON pu.id=p.owner_id AND pu.disabled_at IS NULL
LEFT JOIN resource_grants bg ON bg.kind='bot' AND bg.resource_id=b.id AND bg.user_id=u.id AND bg.revoked_at IS NULL
LEFT JOIN resource_grants pg ON pg.kind='provider' AND pg.resource_id=p.id AND pg.user_id=u.id AND pg.revoked_at IS NULL
WHERE (b.owner_id=u.id OR b.shareable=1 AND bg.id IS NOT NULL)
AND p.id=@provider_id
AND (p.api IN ('openai-completions','openai-responses','anthropic-messages')
    OR (p.owner_id=u.id AND u.role='admin' AND p.api IN ('azure-openai','bedrock-converse-stream','google-generative-ai')))
AND (p.owner_id=u.id AND u.role='admin' OR (p.session_token='' AND p.connection IN ('','{}')))
AND (p.base_url LIKE 'https://%' OR p.owner_id=u.id AND u.role='admin')
AND (p.owner_id=u.id OR p.shareable=1 AND pg.id IS NOT NULL);

-- name: CreateAccount :execrows
INSERT INTO users(id,name,role,default_bot_id,created_at)
SELECT @id,@name,@role,@bot_id,@now
WHERE EXISTS (SELECT 1 FROM users WHERE users.id=@actor_id AND role='admin' AND disabled_at IS NULL);

-- name: CreatePersonalBot :exec
INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at)
VALUES (?,?,'','',?,?);

-- name: StoreUserToken :exec
INSERT INTO user_tokens(digest,user_id,created_at,auth_epoch,expires_at)
SELECT @digest,id,@created_at,auth_epoch,@expires_at FROM users WHERE id=@user_id;

-- name: OpenDeviceSession :execrows
INSERT INTO user_tokens(digest,user_id,created_at,auth_epoch,expires_at,device_session)
SELECT @new_digest,u.id,CAST(unixepoch('subsec')*1000 AS INTEGER),u.auth_epoch,
    min(CAST(@new_expiry AS INTEGER),coalesce(t.expires_at,@new_expiry)),1
FROM active_account_credentials t JOIN users u ON u.id=t.user_id
WHERE t.digest=@access_digest AND t.device_session=0;

-- name: RevokeUserToken :exec
UPDATE user_tokens SET revoked_at=CAST(unixepoch('subsec')*1000 AS INTEGER)
WHERE digest=? AND revoked_at IS NULL AND device_session=1;

-- name: SaveRecoveryCode :exec
INSERT INTO account_recovery(user_id,digest,expires_at) VALUES(?,?,?)
ON CONFLICT(user_id) DO UPDATE SET digest=excluded.digest,expires_at=excluded.expires_at;

-- name: ConsumeRecoveryCode :one
DELETE FROM account_recovery
WHERE digest=? AND expires_at>? AND EXISTS (
    SELECT 1 FROM users WHERE id=account_recovery.user_id AND disabled_at IS NULL
) RETURNING user_id;

-- name: InvalidateAccountLogin :exec
UPDATE users SET auth_epoch=auth_epoch+1 WHERE id=?;

-- name: RuntimeSession :one
SELECT s.* FROM sessions s JOIN bot_workspaces w ON w.user_id=s.user_id AND w.bot_id=s.bot_id
WHERE w.runtime_id=? AND s.execution_id=?;

-- name: AccountAdminEpoch :one
SELECT auth_epoch FROM users WHERE id=? AND role='admin' AND disabled_at IS NULL;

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
SELECT p.id,p.name,p.api,p.base_url,p.models,p.directory_id,p.connection,p.session_token,p.model_configs,p.legacy_route,
    CAST(CASE WHEN p.owner_id=u.id AND u.role='admin' THEN p.api_key ELSE '' END AS TEXT) AS api_key
FROM providers p JOIN users u ON u.id=@user_id AND u.disabled_at IS NULL
WHERE (p.models<>'' OR (p.owner_id=u.id AND u.role='admin'))
AND (p.api IN ('openai-completions','openai-responses','anthropic-messages')
    OR (p.owner_id=u.id AND u.role='admin' AND p.api IN ('azure-openai','bedrock-converse-stream','google-generative-ai')))
AND (p.owner_id=u.id AND u.role='admin' OR (p.session_token='' AND p.connection IN ('','{}')))
AND (p.base_url LIKE 'https://%' OR p.owner_id=u.id AND u.role='admin')
AND (p.owner_id=u.id OR (p.shareable=1 AND EXISTS (
    SELECT 1 FROM resource_grants g WHERE g.kind='provider' AND g.resource_id=p.id AND g.user_id=u.id AND g.revoked_at IS NULL)));

-- name: VisibleBots :many
SELECT b.id,b.name,b.avatar,b.owner_id,b.instructions,b.thinking_level,b.fallback_provider,b.fallback_model_id,b.runner_id,b.cwd,b.context_window,w.runtime_id,
    CAST(coalesce(m.id, 0) AS INTEGER) AS main_session_id,
    CAST(CASE WHEN m.model_provider <> '' OR m.model_id <> '' THEN m.model_provider
        WHEN b.owner_id = w.user_id THEN b.model_provider ELSE '' END AS TEXT) AS model_provider,
    CAST(CASE WHEN m.model_provider <> '' OR m.model_id <> '' THEN m.model_id
        WHEN b.owner_id = w.user_id THEN b.model_id ELSE '' END AS TEXT) AS model_id,
    CAST((SELECT count(*) FROM sessions c
        WHERE c.user_id = w.user_id AND c.bot_id = b.id
          AND (c.channel_key LIKE 'chat:%' OR c.parent_id IS NOT NULL)
          AND NOT EXISTS (SELECT 1 FROM submissions ds WHERE ds.session_id = c.id AND ds.source = 'dream')
          AND (c.parent_id IS NOT NULL OR EXISTS (
              SELECT 1 FROM submissions sub WHERE sub.session_id = c.id AND sub.source IN ('user', 'parent', 'automation')
          ))
          AND EXISTS (SELECT 1 FROM submissions p WHERE p.session_id = c.id AND p.status = 'pending')) AS INTEGER) AS active_sessions,
    CAST((SELECT count(*) FROM automations automation
        WHERE automation.user_id = w.user_id AND automation.bot_id = b.id AND automation.enabled = 1) AS INTEGER) AS enabled_automations,
    CAST(EXISTS (SELECT 1 FROM automations automation
        JOIN automation_runs r ON r.id = (SELECT latest.id FROM automation_runs latest
            WHERE latest.automation_id = automation.id ORDER BY latest.created_at DESC, latest.id DESC LIMIT 1)
        WHERE automation.user_id = w.user_id AND automation.bot_id = b.id AND automation.enabled = 1 AND r.outcome = 'failed' AND r.status = 'failed') AS INTEGER) AS automation_failed
FROM bots b JOIN bot_workspaces w ON w.bot_id=b.id
LEFT JOIN sessions m ON m.bot_id=b.id AND m.user_id=w.user_id AND m.channel_key='main'
JOIN users u ON u.id=w.user_id AND u.disabled_at IS NULL
WHERE w.user_id=? ORDER BY b.id<>u.default_bot_id,b.name,b.id;

-- name: SaveAccountSessionModel :execrows
UPDATE sessions SET model_provider=@provider,model_id=@model,thinking_level=@thinking_level
WHERE sessions.id=@session_id AND sessions.bot_id=@bot_id AND sessions.user_id=@user_id
AND EXISTS (SELECT 1 FROM bots b WHERE b.id=@bot_id AND b.deleted_at IS NULL
    AND (b.owner_id=@user_id OR (b.shareable=1 AND EXISTS (
        SELECT 1 FROM resource_grants g WHERE g.kind='bot' AND g.resource_id=b.id AND g.user_id=@user_id AND g.revoked_at IS NULL))));

-- name: AddAccountBot :one
INSERT INTO bots(id,name,model_provider,model_id,instructions,owner_id,created_at,
    thinking_level,avatar,fallback_provider,fallback_model_id,runner_id,cwd)
VALUES(sqlc.arg(id),sqlc.arg(name),sqlc.arg(model_provider),sqlc.arg(model_id),sqlc.arg(instructions),
    sqlc.arg(owner_id),sqlc.arg(created_at),
    CASE WHEN sqlc.arg(model_id) = '' THEN '' ELSE CAST(sqlc.arg(thinking_level) AS TEXT) END,
    sqlc.arg(avatar),
    coalesce(sqlc.narg(fallback_provider),(SELECT b.fallback_provider FROM users u JOIN bots b ON b.id=u.default_bot_id
        WHERE u.id=sqlc.arg(owner_id) AND b.owner_id=u.id AND b.deleted_at IS NULL),''),
    coalesce(sqlc.narg(fallback_model_id),(SELECT b.fallback_model_id FROM users u JOIN bots b ON b.id=u.default_bot_id
        WHERE u.id=sqlc.arg(owner_id) AND b.owner_id=u.id AND b.deleted_at IS NULL),''),
    coalesce((SELECT b.runner_id FROM users u JOIN bots b ON b.id=u.default_bot_id
        WHERE u.id=sqlc.arg(owner_id) AND b.owner_id=u.id AND b.deleted_at IS NULL),''),
    coalesce((SELECT b.cwd FROM users u JOIN bots b ON b.id=u.default_bot_id
        WHERE u.id=sqlc.arg(owner_id) AND b.owner_id=u.id AND b.deleted_at IS NULL),'')) RETURNING *;

-- name: EditAccountBot :one
UPDATE bots SET name=@name, model_provider=@provider, model_id=@model,
    avatar=coalesce(sqlc.narg(avatar),avatar),
    runner_id=CASE WHEN CAST(@set_workdir AS BOOLEAN) THEN @runner_id ELSE runner_id END,
    cwd=CASE WHEN CAST(@set_workdir AS BOOLEAN) THEN @cwd ELSE cwd END,
    fallback_provider=@fallback_provider, fallback_model_id=@fallback_model_id,
    thinking_level=CASE
        WHEN @model = '' THEN ''
        ELSE coalesce(CAST(sqlc.narg(thinking_level) AS TEXT),
            CASE WHEN model_provider=@provider AND model_id=@model THEN thinking_level ELSE '' END)
        END,
    context_window=CASE WHEN CAST(@set_context_window AS BOOLEAN) THEN sqlc.narg(context_window) ELSE context_window END,
    instructions=coalesce(sqlc.narg(instructions),instructions)
WHERE bots.id=@id AND bots.owner_id=@user_id AND bots.deleted_at IS NULL
AND (NOT CAST(@set_workdir AS BOOLEAN)
    OR EXISTS (SELECT 1 FROM users u WHERE u.id=@user_id AND u.role='admin' AND u.disabled_at IS NULL))
RETURNING *;

-- name: ArchiveAccountBot :execrows
UPDATE bots SET deleted_at=@now,shareable=0 WHERE bots.id=@id AND owner_id=@user_id AND deleted_at IS NULL
AND bots.id<>(SELECT default_bot_id FROM users WHERE users.id=@user_id);

-- name: OwnHTTPProviders :many
SELECT p.id,p.name,p.api,p.base_url,p.models,p.created_at,CAST(p.api_key<>'' AS INTEGER) AS has_key,
    p.directory_id,p.connection,CAST(p.session_token<>'' AS INTEGER) AS has_session_token,
    p.model_configs,p.legacy_route
FROM providers p JOIN users u ON u.id=p.owner_id AND u.disabled_at IS NULL
WHERE p.owner_id=?
AND (p.api IN ('openai-completions','openai-responses','anthropic-messages')
    OR (u.role='admin' AND p.api IN ('azure-openai','bedrock-converse-stream','google-generative-ai')))
ORDER BY p.name,p.id;

-- name: SaveAccountProvider :one
INSERT INTO providers(id,owner_id,name,api,base_url,api_key,models,created_at)
SELECT sqlc.arg(id), u.id, sqlc.arg(name), sqlc.arg(api), sqlc.arg(base_url), sqlc.arg(api_key), sqlc.arg(models),
    max(CAST(sqlc.arg(created_at) AS INTEGER), coalesce((SELECT last_created_at + 1 FROM account_deleted_providers WHERE provider_id = sqlc.arg(id)), 0))
FROM users u WHERE u.id = sqlc.arg(owner_id) AND u.disabled_at IS NULL
    AND (CAST(sqlc.arg(base_url) AS TEXT) LIKE 'https://%' OR u.role='admin')
ON CONFLICT(id) DO UPDATE SET name=excluded.name, api=excluded.api, base_url=excluded.base_url,
    api_key=CASE WHEN excluded.api_key='' THEN providers.api_key ELSE excluded.api_key END, models=excluded.models
WHERE providers.owner_id=excluded.owner_id
    AND providers.api IN ('openai-completions','openai-responses','anthropic-messages')
    AND providers.session_token='' AND providers.connection IN ('','{}')
    AND (providers.legacy_route='' OR (providers.api=excluded.api AND providers.base_url=excluded.base_url))
    AND (providers.api_key='' OR excluded.api_key<>'' OR (providers.api=excluded.api AND providers.base_url=excluded.base_url))
RETURNING id,name,api,base_url,models,created_at,CAST(api_key<>'' AS INTEGER) AS has_key;

-- name: SaveAdminAccountProvider :one
INSERT INTO providers(id,owner_id,name,api,base_url,api_key,models,created_at,directory_id,connection,session_token,model_configs,legacy_route,builtin_id)
SELECT sqlc.arg(id), u.id, sqlc.arg(name), sqlc.arg(api), sqlc.arg(base_url), sqlc.arg(api_key), sqlc.arg(models),
    max(CAST(sqlc.arg(created_at) AS INTEGER), coalesce((SELECT last_created_at + 1 FROM account_deleted_providers WHERE provider_id = sqlc.arg(id)), 0)),
    sqlc.arg(directory_id), sqlc.arg(connection), sqlc.arg(session_token), sqlc.arg(model_configs), sqlc.arg(legacy_route), sqlc.arg(builtin_id)
FROM users u WHERE u.id = sqlc.arg(owner_id) AND u.role='admin' AND u.disabled_at IS NULL
ON CONFLICT(id) DO UPDATE SET name=excluded.name, api=excluded.api, base_url=excluded.base_url,
    api_key=CASE WHEN excluded.api_key='' THEN providers.api_key ELSE excluded.api_key END,
    models=excluded.models, directory_id=excluded.directory_id, connection=excluded.connection,
    session_token=CASE WHEN excluded.session_token='' AND excluded.api_key='' THEN providers.session_token ELSE excluded.session_token END,
    model_configs=excluded.model_configs, legacy_route=excluded.legacy_route, builtin_id=excluded.builtin_id
WHERE providers.owner_id=excluded.owner_id
RETURNING id,name,api,base_url,models,created_at,CAST(api_key<>'' AS INTEGER) AS has_key,
    directory_id,connection,CAST(session_token<>'' AS INTEGER) AS has_session_token,model_configs,legacy_route;

-- name: AccountRunners :many
SELECT r.id,r.name,r.kind,r.description,r.created_at,r.updated_at FROM runners r
LEFT JOIN resource_grants g ON g.resource_id=r.id AND g.kind='runner' AND g.revoked_at IS NULL
WHERE r.kind='runner' AND r.cleanup_required=0
AND NOT EXISTS (SELECT 1 FROM docker_runners d WHERE d.runner_id=r.id)
AND (NOT EXISTS (SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id=r.id)
     OR EXISTS (SELECT 1 FROM users u WHERE u.id=@user_id AND u.role='admin' AND u.disabled_at IS NULL))
AND ((r.owner_id=@user_id AND g.id IS NULL) OR (r.shareable=1 AND g.user_id=@user_id))
ORDER BY r.name,r.id;

-- name: AddAccountRunner :one
INSERT INTO runners(id,name,kind,owner_id,description,created_at,updated_at)
VALUES(?,?,'runner',?,?,@now,@now)
RETURNING id,name,kind,description,created_at,updated_at;

-- name: EditAccountRunner :one
UPDATE runners SET name=@name,description=coalesce(sqlc.narg(description),description),updated_at=@now
WHERE runners.id=@id AND owner_id=@user_id AND runners.kind='runner' AND cleanup_required=0
AND NOT EXISTS (SELECT 1 FROM docker_runners d WHERE d.runner_id=runners.id)
AND (NOT EXISTS (SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id=runners.id)
     OR EXISTS (SELECT 1 FROM users u WHERE u.id=@user_id AND u.role='admin' AND u.disabled_at IS NULL))
AND NOT EXISTS (SELECT 1 FROM resource_grants g WHERE g.kind='runner' AND g.resource_id=runners.id AND g.revoked_at IS NULL)
RETURNING id,name,kind,description,created_at,updated_at;

-- name: OwnedResources :many
SELECT 'bot' AS kind,id,name,shareable FROM bots WHERE bots.owner_id=@user_id AND deleted_at IS NULL
UNION ALL SELECT 'provider',id,name,shareable FROM providers WHERE providers.owner_id=@user_id AND api IN ('openai-completions','openai-responses','anthropic-messages')
UNION ALL SELECT 'runner',id,name,shareable FROM runners WHERE runners.owner_id=@user_id AND kind='runner' AND cleanup_required=0
AND NOT EXISTS (SELECT 1 FROM docker_runners d WHERE d.runner_id=runners.id)
AND NOT EXISTS (SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id=runners.id);

-- name: ShareBot :execrows
UPDATE bots SET shareable=? WHERE id=? AND owner_id=? AND deleted_at IS NULL;

-- name: ShareProvider :execrows
UPDATE providers SET shareable=? WHERE id=? AND owner_id=? AND api IN ('openai-completions','openai-responses','anthropic-messages');

-- name: ShareRunner :execrows
UPDATE runners SET shareable=? WHERE id=? AND owner_id=? AND kind='runner' AND cleanup_required=0
AND NOT EXISTS (SELECT 1 FROM docker_runners d WHERE d.runner_id=runners.id)
AND NOT EXISTS (SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id=runners.id);

-- name: RevokeAllGrants :exec
UPDATE resource_grants SET revoked_at=? WHERE kind=? AND resource_id=? AND revoked_at IS NULL;

-- name: ChangeUserAccess :execrows
UPDATE users SET auth_epoch=auth_epoch+CASE
    WHEN sqlc.narg(new_role) IS NOT NULL AND sqlc.narg(new_role) <> role
      OR CAST(@suspend AS INTEGER)=1 AND disabled_at IS NULL
      OR CAST(@suspend AS INTEGER)=0 AND disabled_at IS NOT NULL THEN 1 ELSE 0 END,
 role=coalesce(sqlc.narg(new_role),role),
 disabled_at=CASE WHEN CAST(@suspend AS INTEGER)=1 THEN coalesce(disabled_at,@now) WHEN CAST(@suspend AS INTEGER)=0 THEN NULL ELSE disabled_at END
WHERE users.id=@user_id AND EXISTS (
    SELECT 1 FROM users actor WHERE actor.id=@actor_id AND actor.role='admin' AND actor.disabled_at IS NULL
) AND (role<>'admin' OR disabled_at IS NOT NULL
    OR (coalesce(sqlc.narg(new_role),role)='admin' AND CAST(@suspend AS INTEGER)<>1) OR EXISTS (
    SELECT 1 FROM users other WHERE other.id<>@user_id AND other.role='admin' AND other.disabled_at IS NULL
      AND (EXISTS (SELECT 1 FROM active_account_credentials t WHERE t.user_id=other.id)
           OR EXISTS (SELECT 1 FROM account_recovery r WHERE r.user_id=other.id
                      AND r.expires_at>@now))
));

-- name: StoreClaim :execrows
INSERT INTO account_claims(digest,name,role,issued_by,expires_at,auth_epoch)
SELECT @digest,@name,@role,users.id,@expires_at,users.auth_epoch FROM users
WHERE users.id=@actor_id AND users.role='admin' AND users.disabled_at IS NULL
AND NOT EXISTS (SELECT 1 FROM users WHERE name=@name)
ON CONFLICT(name) DO UPDATE SET digest=excluded.digest,role=excluded.role,
    issued_by=excluded.issued_by,expires_at=excluded.expires_at,auth_epoch=excluded.auth_epoch
WHERE account_claims.expires_at<=@now;

-- name: ConsumeClaim :one
DELETE FROM account_claims WHERE digest=? AND expires_at>? AND EXISTS (
    SELECT 1 FROM users WHERE id=account_claims.issued_by AND role='admin'
    AND disabled_at IS NULL AND users.auth_epoch=account_claims.auth_epoch
)
RETURNING name,role,issued_by;

-- name: IsPersonalAccountSession :one
SELECT EXISTS (
    SELECT 1 FROM sessions s
    WHERE s.id = @session_id AND s.user_id = @user_id
      AND s.channel_key NOT LIKE 'event:%'
      AND s.channel_key NOT LIKE 'automation:%'
      AND s.channel_key NOT LIKE 'dream:%'
      AND NOT EXISTS (
          SELECT 1 FROM submissions i WHERE i.session_id = s.id
            AND i.source IN ('task', 'dream')
      )
      AND NOT EXISTS (SELECT 1 FROM automation_runs r WHERE r.session_id = s.id)
      AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.responsible_session_id = s.id)
) AS writable;

-- name: GetAccountPreferences :one
SELECT * FROM account_preferences WHERE user_id = ?;

-- name: SetAccountContextWindow :execrows
INSERT INTO account_preferences(user_id, context_window)
SELECT id, sqlc.arg(context_window) FROM users WHERE id = sqlc.arg(user_id) AND disabled_at IS NULL
ON CONFLICT(user_id) DO UPDATE SET context_window = excluded.context_window;

-- name: SetAccountQuietHours :execrows
INSERT INTO account_preferences(user_id, quiet_hours_start, quiet_hours_end, quiet_hours_timezone)
SELECT id, sqlc.arg(quiet_hours_start), sqlc.arg(quiet_hours_end), sqlc.arg(quiet_hours_timezone)
FROM users WHERE id = sqlc.arg(user_id) AND disabled_at IS NULL
ON CONFLICT(user_id) DO UPDATE SET quiet_hours_start = excluded.quiet_hours_start,
  quiet_hours_end = excluded.quiet_hours_end, quiet_hours_timezone = excluded.quiet_hours_timezone;

-- name: SetAccountProviderGroups :execrows
INSERT INTO account_preferences(user_id, provider_groups)
SELECT id, sqlc.arg(provider_groups) FROM users WHERE id = sqlc.arg(user_id) AND disabled_at IS NULL
ON CONFLICT(user_id) DO UPDATE SET provider_groups = excluded.provider_groups;

-- name: GetOwnedAccountProvider :one
SELECT p.* FROM providers p JOIN users u ON u.id = p.owner_id
WHERE p.id = sqlc.arg(id) AND u.id = sqlc.arg(user_id) AND u.disabled_at IS NULL;

-- name: DeleteOwnedAccountProvider :one
DELETE FROM providers WHERE providers.id = sqlc.arg(id) AND owner_id = sqlc.arg(user_id)
  AND (
    api IN ('openai-completions','openai-responses','anthropic-messages','google-generative-ai')
    OR (api = 'oar' AND (runner_id NOT IN ('', 'local') OR EXISTS (SELECT 1 FROM users WHERE users.id = sqlc.arg(user_id) AND role = 'admin' AND disabled_at IS NULL)))
  )
  AND EXISTS (SELECT 1 FROM users WHERE users.id = sqlc.arg(user_id) AND disabled_at IS NULL)
RETURNING created_at;

-- name: RememberDeletedAccountProvider :exec
INSERT INTO account_deleted_providers(provider_id, last_created_at) VALUES (?, ?)
ON CONFLICT(provider_id) DO UPDATE SET last_created_at = max(last_created_at, excluded.last_created_at);

-- name: ActivateAccountBotAvatar :one
UPDATE bots SET avatar = 'upload'
WHERE bots.id = sqlc.arg(id) AND owner_id = sqlc.arg(user_id) AND deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM users WHERE users.id = sqlc.arg(user_id) AND disabled_at IS NULL)
RETURNING *;

-- name: GetAccountBotAvatar :one
SELECT i.content_type, i.data FROM bot_avatars i JOIN bots b ON b.id = i.bot_id
JOIN users owner ON owner.id = b.owner_id AND owner.disabled_at IS NULL
JOIN users caller ON caller.id = sqlc.arg(user_id) AND caller.disabled_at IS NULL
WHERE i.bot_id = sqlc.arg(bot_id) AND b.deleted_at IS NULL AND (b.owner_id = caller.id OR
    b.shareable = 1 AND EXISTS (SELECT 1 FROM resource_grants g WHERE g.kind = 'bot'
    AND g.resource_id = b.id AND g.user_id = caller.id AND g.revoked_at IS NULL));

-- name: SeedOwnerAccountPreferences :exec
INSERT INTO account_preferences(user_id, provider_groups, context_window, quiet_hours_start, quiet_hours_end, quiet_hours_timezone)
SELECT 'owner', s.provider_groups, s.context_window, n.quiet_hours_start, n.quiet_hours_end, n.quiet_hours_timezone
FROM system_settings s CROSS JOIN notification_settings n WHERE s.id = 1 AND n.id = 1
ON CONFLICT(user_id) DO NOTHING;
