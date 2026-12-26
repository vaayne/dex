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
