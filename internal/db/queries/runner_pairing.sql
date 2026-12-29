-- name: IssueRunnerCode :execrows
INSERT INTO runner_pairing (runner_id, code_digest, expires_at)
SELECT id, @code_digest, @expires_at FROM runners WHERE id = @runner_id AND kind = 'runner'
ON CONFLICT (runner_id) DO UPDATE SET code_digest = excluded.code_digest, expires_at = excluded.expires_at
WHERE runner_pairing.credential_digest = '';

-- name: RedeemRunnerCode :execrows
UPDATE runner_pairing SET code_digest = '', expires_at = 0, credential_digest = @credential_digest, pairing_changed_at = @now
WHERE runner_id = @runner_id AND code_digest = @code_digest AND expires_at > @now AND credential_digest = '';

-- name: GetRunnerCredential :one
SELECT credential_digest FROM runner_pairing WHERE runner_id = ?;

-- name: RevokeRunnerCredential :exec
UPDATE runner_pairing SET credential_digest = '', code_digest = '', expires_at = 0,
    pairing_changed_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
WHERE runner_id = ?;

-- name: HasStaleRunnerPairing :one
SELECT EXISTS (
    SELECT 1 FROM runners r LEFT JOIN runner_pairing p ON r.id = p.runner_id
    WHERE r.kind = 'runner' AND r.id IN (@workdir, @provider)
      AND (coalesce(p.credential_digest, '') = '' OR p.pairing_changed_at > @created_at)
);

-- name: GetRunnerPairingTime :one
-- Keep the revocation time for older inputs. New unpaired inputs use the normal tool checks.
SELECT pairing_changed_at FROM runner_pairing
WHERE runner_id = @runner_id AND (credential_digest <> '' OR pairing_changed_at > @created_at);

-- name: GetPersonalRunner :one
SELECT r.id, r.owner_id, r.created_at, r.config, r.cleanup_required, u.auth_epoch,
       coalesce(p.credential_digest, '') AS credential_digest
FROM runners r JOIN users u ON u.id = r.owner_id AND u.disabled_at IS NULL
LEFT JOIN runner_pairing p ON p.runner_id = r.id
WHERE r.id = @runner_id AND r.kind = 'runner' AND (r.owner_id = @owner_id OR @owner_id = '')
  AND NOT EXISTS (SELECT 1 FROM resource_grants g
                  WHERE g.kind = 'runner' AND g.resource_id = r.id AND g.revoked_at IS NULL);

-- name: ListPersonalRunnerChoices :many
SELECT r.id, r.name, r.description
FROM runners r JOIN users u ON u.id = r.owner_id AND u.disabled_at IS NULL
WHERE r.owner_id = @user_id AND r.kind = 'runner' AND r.cleanup_required = 0
AND NOT EXISTS (SELECT 1 FROM docker_runners d WHERE d.runner_id = r.id)
AND NOT EXISTS (SELECT 1 FROM docker_runner_hosts h WHERE h.runner_id = r.id)
AND NOT EXISTS (SELECT 1 FROM resource_grants g
                WHERE g.kind = 'runner' AND g.resource_id = r.id AND g.revoked_at IS NULL)
ORDER BY r.name, r.id;

-- name: ListAccountRecentProjects :many
WITH activity AS (
    SELECT c.cwd, c.id, max(c.created_at, coalesce(max(s.created_at), 0), coalesce(max(s.settled_at), 0)) AS updated_at
    FROM sessions c LEFT JOIN submissions s ON s.session_id = c.id
    WHERE c.user_id = @user_id AND c.bot_id = @bot_id AND c.cwd <> ''
    AND (c.runner_id = @runner_id OR (@runner_id = 'local' AND c.runner_id = ''
        AND EXISTS (SELECT 1 FROM bots b WHERE b.id=c.bot_id AND b.owner_id=c.user_id AND b.runner_id IN ('', 'local'))))
    AND (c.channel_key = 'main' OR c.channel_key LIKE 'chat:%')
    GROUP BY c.id
)
SELECT cwd FROM activity
GROUP BY cwd
ORDER BY max(updated_at) DESC, max(id) DESC;
