-- name: SaveEmail :exec
INSERT INTO email_messages(account,message,received,sender,reply_to,message_id,subject,body,truncated)
VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(account,message) DO NOTHING;

-- name: ResetMailbox :exec
DELETE FROM email_messages WHERE account=?;

-- name: MailAccounts :many
SELECT id AS account,name,CAST(json_extract(config,'$.from') AS TEXT) AS sender
FROM event_subscriptions WHERE plugin_name='email' AND enabled=1 AND bot_id=@bot
ORDER BY name,id LIMIT 20 OFFSET @skip;

-- name: SearchMail :many
SELECT m.message,m.received,m.sender,m.subject,m.truncated FROM email_messages m
JOIN event_subscriptions s ON s.id=m.account
WHERE s.plugin_name='email' AND s.enabled=1 AND s.bot_id=@bot AND m.account=@account
AND (CAST(@term AS TEXT)='' OR instr(lower(m.subject),lower(@term))>0
    OR instr(lower(m.sender),lower(@term))>0 OR instr(lower(m.body),lower(@term))>0)
ORDER BY m.received DESC,m.message DESC LIMIT 10 OFFSET @skip;

-- name: ReadMail :one
SELECT m.message,m.received,m.sender,m.subject,m.truncated,m.reply_to,m.message_id,
CAST(substr(m.body,1+CAST(@skip AS INTEGER),4096) AS TEXT) AS body,
CAST(length(m.body) AS INTEGER) AS size
FROM email_messages m JOIN event_subscriptions s ON s.id=m.account
WHERE s.plugin_name='email' AND s.enabled=1 AND s.bot_id=@bot AND m.account=@account AND m.message=@message;

-- name: ClaimApprovedEmail :execrows
-- Remove the frozen payload before contacting SMTP. A crash leaves the unknown outcome.
UPDATE questions SET approval=NULL WHERE questions.id=@id AND action='email' AND questions.status='answered'
AND approval IS NOT NULL AND answer_submission_id=@answer AND outcome=@outcome
AND EXISTS (SELECT 1 FROM submissions WHERE submissions.id=@answer AND submissions.status='pending' AND stop_requested=0);

-- name: SetEmailOutcome :exec
UPDATE questions SET outcome=@outcome WHERE id=@id;

-- name: SetEmailAnswer :exec
UPDATE submissions SET content=@content WHERE id=@id;
