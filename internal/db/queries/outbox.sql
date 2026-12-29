-- name: SupersedeOutboxTopicFiles :exec
-- Run before SupersedeOutboxTopic in the same transaction. A frozen or sent
-- text row keeps its attachment. The status trigger releases canceled snapshots.
UPDATE outbox_messages
SET status = 'superseded'
WHERE kind = 'file' AND status = 'pending' AND id IN (
    SELECT 'file:' || parent.id FROM outbox_messages parent
    WHERE parent.session_id = @session_id AND parent.peer = @peer
      AND parent.topic_key = @topic_key AND @topic_key != ''
      AND parent.status = 'pending' AND parent.rendered_message = ''
);

-- name: SupersedeOutboxTopic :execrows
UPDATE outbox_messages
SET status = 'superseded'
WHERE session_id = @session_id AND peer = @peer
  AND topic_key = @topic_key AND @topic_key != ''
  AND status = 'pending' AND rendered_message = '';

-- name: InsertOutboxMessage :execrows
INSERT INTO outbox_messages (
    id, event_id, bot_id, session_id, source_submission_id,
    kind, peer, channel_context, topic_key, body, reason, status, created_at, delivered_at, rendered_message, deliver_after
) VALUES (
    @id, @event_id, @bot_id, @session_id, @source_submission_id,
    @kind, @peer, coalesce(nullif(CAST(@channel_context AS TEXT), ''), '{}'),
    @topic_key, @body, @reason, @status, @created_at, @delivered_at, @rendered_message, @deliver_after
)
ON CONFLICT (event_id, channel, target) DO NOTHING;

-- name: FindNotificationReceipt :one
-- A notification event keeps its first destination, even if settings change before replay.
SELECT o.id FROM outbox_messages o WHERE o.event_id = @event_id
ORDER BY (o.channel = 'web') ASC, o.rowid ASC
LIMIT 1;

-- name: GetOutboxMessage :one
SELECT * FROM outbox_messages WHERE id = ?;

-- name: GetPendingAutomationOutboxPeer :one
-- The event ID stays the same across upgrades and retries.
SELECT peer FROM outbox_messages WHERE event_id = ? AND kind = 'automation' AND status = 'pending';

-- name: CreateNotificationFile :exec
INSERT INTO outbox_messages (id, event_id, bot_id, session_id, source_submission_id,
    kind, peer, channel_context, body, created_at, deliver_after)
SELECT 'file:' || o.id, 'file:' || o.event_id, o.bot_id, o.session_id, o.source_submission_id,
    'file', o.peer, o.channel_context, @name, o.created_at, o.deliver_after
FROM outbox_messages o WHERE o.id = @notification_id AND o.status = 'pending';

-- name: InsertNotificationFileSnapshot :execrows
-- A pairing trigger can fail the file row before the snapshot exists.
INSERT INTO outbox_files (id, bot_id, operation_key, submission_id, outbox_id, name, mime_type, body, artifact_id, artifact_version)
SELECT @id, @bot_id, @operation_key, @submission_id, @outbox_id, @name, @mime_type, @body, @artifact_id, @artifact_version
WHERE EXISTS (SELECT 1 FROM outbox_messages o WHERE o.id = @outbox_id AND o.status = 'pending');

-- name: CountOutboxFileSnapshots :one
SELECT count(*) FROM outbox_files WHERE submission_id = ?;

-- name: GetOutboxFile :one
SELECT operation_key, name, mime_type, length(body) AS size, body FROM outbox_files WHERE outbox_id = ?;

-- name: ListPendingOutboxMessages :many
-- Deferred messages do not hold the queue. Keep rows with retry_at so the sender
-- can hold later rows for the same peer. An earlier input without a terminal reply
-- can also hold the queue before it has an Outbox row.
SELECT o.id, o.session_id, o.source_submission_id, o.kind, o.peer, o.channel_context,
       o.reason, o.created_at, o.rendered_message, o.attempts, o.retry_at, o.error
FROM outbox_messages o
JOIN sessions c ON c.id = o.session_id
LEFT JOIN submissions src ON src.id = o.source_submission_id
WHERE o.status = 'pending'
  AND o.bot_id = @bot_id AND o.channel = @channel AND o.deliver_after <= @now
  AND (sqlc.narg(account_user) IS NULL OR c.user_id = sqlc.narg(account_user)
       AND (EXISTS (SELECT 1 FROM account_channel_inputs a WHERE a.submission_id = src.id AND a.runtime_id = sqlc.narg(runtime_id))
            OR (o.kind IN ('control', 'feedback') AND (
                (o.id GLOB 'account-notice:*' AND EXISTS (
                    SELECT 1 FROM account_channel_bindings b
                    WHERE b.runtime_id = sqlc.narg(runtime_id) AND b.platform = o.channel AND b.generation = o.topic_key))
                OR (o.event_id GLOB 'control:*' AND o.source_submission_id IS NULL)))
            OR (o.kind = 'command' AND o.source_submission_id IS NULL
                AND EXISTS (
                    SELECT 1 FROM account_channel_bindings b
                    WHERE b.runtime_id = sqlc.narg(runtime_id) AND b.platform = o.channel))
            OR ((o.kind IN ('proactive', 'question') OR (o.kind = 'file' AND NOT (o.id GLOB 'file:automation:*')))
                AND EXISTS (
                    SELECT 1 FROM account_channel_bindings b
                    WHERE b.runtime_id = sqlc.narg(runtime_id) AND b.platform = o.channel))
            OR ((o.kind = 'automation' OR o.kind = 'file' AND o.id GLOB 'file:automation:*')
                AND EXISTS (
                    SELECT 1 FROM account_channel_bindings b
                    WHERE b.runtime_id = sqlc.narg(runtime_id) AND b.platform = o.channel
                      AND b.generation = o.channel_context ->> 'automationGeneration'))))
  AND (
      o.kind != 'reply'
      OR NOT EXISTS (
          SELECT 1 FROM submissions p JOIN sessions pc ON pc.id = p.session_id
          WHERE p.status = 'pending' AND p.origin = o.peer
            AND p.rowid < coalesce(src.rowid, o.rowid)
            AND p.source = 'user' AND p.channel_revoked = 0
            AND pc.bot_id = o.bot_id AND pc.user_id = c.user_id
            AND NOT EXISTS (
                SELECT 1 FROM outbox_messages prior
                WHERE prior.source_submission_id = p.id
                  AND prior.kind IN ('reply', 'question') AND prior.status IN ('sent', 'failed')
            )
      )
  )
ORDER BY (o.kind IN ('control', 'feedback')) DESC, coalesce(src.rowid, o.rowid), o.rowid;

-- name: FreezeOutboxMessage :execrows
UPDATE outbox_messages SET rendered_message = @rendered_message
WHERE id = @id AND status = 'pending' AND rendered_message = '';

-- name: CancelPendingQuestionOutboxBySource :exec
UPDATE outbox_messages
SET status = 'superseded'
WHERE kind = 'question' AND status = 'pending' AND source_submission_id = @source_submission_id;

-- name: CancelPendingQuestionOutboxBySession :exec
UPDATE outbox_messages
SET status = 'superseded'
WHERE kind = 'question' AND status = 'pending' AND session_id = @session_id;

-- name: SupersedeOutboxByID :exec
UPDATE outbox_messages
SET status = 'superseded'
WHERE id = @id AND status = 'pending';

-- name: SetOutboxError :exec
UPDATE outbox_messages SET retry_at = @retry_at, error = @reason, attempts = attempts + 1
WHERE id = @id AND status = 'pending';

-- name: FailOutboxMessage :exec
UPDATE outbox_messages SET status = 'failed', retry_at = 0, error = @reason
WHERE status = 'pending' AND (id = @id OR (kind = 'file' AND id = 'file:' || @id));

-- name: MarkOutboxSent :exec
UPDATE outbox_messages SET status = 'sent', delivered_at = @delivered_at, remote_ids = @remote_ids, retry_at = 0, error = ''
WHERE id = @id AND status IN ('pending', 'failed');

-- name: SetSubmissionExitAction :exec
UPDATE submissions SET exit_action = @exit_action WHERE id = @id AND status = 'pending';

-- name: InsertStoppedOutboxForSession :exec
INSERT INTO outbox_messages (
    id, event_id, bot_id, session_id, source_submission_id,
    kind, peer, channel_context, reason, status, created_at
)
SELECT s.id, 'reply:' || @bot_id || ':' || s.id, @bot_id, s.session_id, s.id,
    'reply', s.origin, s.channel_context, 'stopped', 'pending', @now
FROM submissions s
WHERE s.session_id = @session_id AND s.status = 'pending' AND s.source = 'user'
  AND (s.origin LIKE 'telegram:%' OR s.origin LIKE 'feishu:%' OR s.origin LIKE 'wechat:%')
  AND s.channel_revoked = 0
ON CONFLICT DO NOTHING;

-- name: ListTimelineNotifications :many
-- The submission is the trusted origin even when a Web task also has a channel target.
-- rowid is only a live read position; history sends the durable ID as its cursor.
SELECT CAST(o.rowid AS INTEGER) AS position, o.id, o.body, o.created_at
FROM outbox_messages o
LEFT JOIN submissions s ON s.id = o.source_submission_id AND s.session_id = o.session_id
JOIN sessions c ON c.id = o.session_id AND c.bot_id = o.bot_id
JOIN bots a ON a.id = c.bot_id
WHERE o.channel = 'web' AND o.session_id = @session_id AND o.bot_id = @bot_id
  AND c.user_id = coalesce(nullif(CAST(@user_id AS TEXT), ''), 'owner')
  AND (c.channel_key = 'main' OR c.channel_key LIKE 'chat:%')
  AND (o.source_submission_id IS NULL OR s.origin = 'web' OR s.source <> 'user')
  AND o.rowid > CAST(@after_position AS INTEGER)
  AND (CAST(@before_id AS TEXT) = '' OR o.rowid < (SELECT CAST(prior.rowid AS INTEGER) FROM outbox_messages prior
      WHERE prior.id = @before_id AND prior.channel = 'web' AND prior.session_id = @session_id AND prior.bot_id = @bot_id))
ORDER BY o.rowid DESC
LIMIT @page_size;

-- name: SetRequiredChannelReply :execrows
UPDATE submissions SET required_reply_id = @outbox_id
WHERE id = @submission_id AND source = 'user'
  AND (origin LIKE 'telegram:%' OR origin LIKE 'feishu:%');

-- name: GetChannelReactionReceipt :one
SELECT s.status, s.stop_requested, s.reason, s.exit_action, s.required_reply_id,
       coalesce(o.status, '') AS reply_status
FROM submissions s LEFT JOIN outbox_messages o ON o.id = s.required_reply_id
WHERE s.id = ?;

-- name: GetOutboxMessageBody :one
SELECT body FROM outbox_messages WHERE id = ?;

-- name: AdvanceOutboxMessage :execrows
-- Replace the frozen remainder and commit its receipt in one write.
UPDATE outbox_messages
SET rendered_message = @remaining,
    remote_ids = CASE WHEN CAST(@remote_id AS TEXT) = '' THEN remote_ids
        ELSE json_insert(remote_ids, '$[#]', json_object('id', @remote_id, 'kind', CAST(@remote_kind AS TEXT))) END,
    status = CASE WHEN sqlc.narg(finished_at) IS NULL THEN 'pending' ELSE 'sent' END,
    delivered_at = sqlc.narg(finished_at), retry_at = 0, error = '', attempts = 0
WHERE id = @id AND status = 'pending' AND rendered_message = @previous;

-- name: RecordLateOutboxReceipt :execrows
UPDATE outbox_messages
SET remote_ids = json_insert(remote_ids, '$[#]', json_object('id', CAST(@remote_id AS TEXT), 'kind', CAST(@remote_kind AS TEXT)))
WHERE id = @id AND status = 'failed'
  AND NOT EXISTS (SELECT 1 FROM json_each(remote_ids) r WHERE r.value ->> 'id' = @remote_id);
