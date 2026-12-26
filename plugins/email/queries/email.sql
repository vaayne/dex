-- name: SaveEmail :exec
INSERT INTO email_messages(account,message,received,sender,reply_to,message_id,subject,body,truncated)
VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(account,message) DO NOTHING;

-- name: ResetMailbox :exec
DELETE FROM email_messages WHERE account=?;

-- name: SearchMail :many
SELECT m.message,m.received,m.sender,m.subject,m.truncated FROM email_messages m
WHERE m.account=@account
AND (CAST(@term AS TEXT)='' OR instr(lower(m.subject),lower(@term))>0
    OR instr(lower(m.sender),lower(@term))>0 OR instr(lower(m.body),lower(@term))>0)
ORDER BY m.received DESC,m.message DESC LIMIT 10 OFFSET @skip;

-- name: ReadMail :one
SELECT m.message,m.received,m.sender,m.subject,m.truncated,m.reply_to,m.message_id,
CAST(substr(m.body,1+CAST(@skip AS INTEGER),4096) AS TEXT) AS body,
CAST(length(m.body) AS INTEGER) AS size
FROM email_messages m
WHERE m.account=@account AND m.message=@message;
