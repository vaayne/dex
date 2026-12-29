-- name: SaveAccountWebInput :exec
INSERT INTO account_web_inputs (submission_id, request_id, grant)
VALUES (@submission_id, @request_id, @grant);

-- name: AccountWebInput :one
SELECT w.* FROM account_web_inputs w
JOIN submissions s ON s.id=w.submission_id
WHERE s.id=@id AND s.session_id=@session_id AND s.user_id=@user_id;
