-- name: GetTelegramAlbumMember :one
SELECT * FROM telegram_album_members WHERE source_key = ?;

-- name: StoreTelegramAlbumMember :execrows
INSERT INTO telegram_album_members (source_key, channel_id, account_id, sender_id, peer, group_key, input_json, received_at)
SELECT @source_key, t.channel_id, @account_id, @sender_id, @peer, @group_key, @input_json, @received_at
FROM telegram_settings t
WHERE t.channel_id = @channel_id
  AND substr(t.token, 1, instr(t.token, ':') - 1) = @account_id
  AND instr(',' || replace(t.allowed_users, ' ', '') || ',', ',' || @sender_id || ',') > 0
ON CONFLICT DO NOTHING;

-- name: ListCollectingTelegramAlbums :many
SELECT group_key, CAST(min(received_at) AS INTEGER) AS first_at, CAST(max(received_at) AS INTEGER) AS last_at, count(*) AS members
FROM telegram_album_members WHERE channel_id = ? AND state = 'collecting'
GROUP BY group_key ORDER BY min(received_at), min(rowid);

-- name: ListUnsealedTelegramAlbumMembers :many
SELECT * FROM telegram_album_members
WHERE channel_id = ? AND group_key = ? AND state = 'collecting'
ORDER BY received_at, rowid LIMIT 10;

-- name: SealTelegramAlbumMembers :exec
UPDATE telegram_album_members SET batch_source = @batch_source, state = 'sealed'
WHERE channel_id = @channel_id AND state = 'collecting'
  AND source_key IN (SELECT value FROM json_each(@sources));

-- name: ListSealedTelegramAlbums :many
SELECT batch_source FROM telegram_album_members
WHERE channel_id = ? AND state = 'sealed'
GROUP BY batch_source ORDER BY min(received_at), min(rowid);

-- name: ListTelegramAlbumBatchMembers :many
SELECT * FROM telegram_album_members
WHERE channel_id = ? AND batch_source = ? AND state = 'sealed'
ORDER BY received_at, rowid;

-- name: HasEarlierTelegramAlbumBatch :one
SELECT EXISTS(SELECT 1 FROM telegram_album_members m WHERE m.channel_id = @channel_id
 AND m.group_key = @group_key AND m.batch_source <> ''
 AND (m.received_at, m.rowid) < (SELECT first.received_at, first.rowid FROM telegram_album_members first
   WHERE first.channel_id = @channel_id AND first.batch_source = @batch_source
   ORDER BY first.received_at, first.rowid LIMIT 1));

-- name: TransferTelegramAlbumMembers :exec
UPDATE telegram_album_members SET state = 'transferred', input_json = '{}'
WHERE channel_id = ? AND batch_source = ? AND state = 'sealed';

-- name: ListDiscardedTelegramAlbumMembers :many
SELECT * FROM telegram_album_members
WHERE channel_id = ? AND state = 'discarded' AND peer NOT LIKE 'telegram:-%' AND input_json <> '{}';

-- name: ClearDiscardedTelegramAlbumMember :exec
UPDATE telegram_album_members SET input_json = '{}'
WHERE channel_id = ? AND source_key = ? AND state = 'discarded';

-- name: IsTelegramAlbumSealed :one
SELECT EXISTS(SELECT 1 FROM telegram_album_members
WHERE channel_id = @channel_id AND batch_source = @batch_source AND state = 'sealed'
 AND peer = @peer AND account_id = @account_id AND sender_id = @sender_id);

-- name: DiscardPrivateTelegramAlbums :exec
UPDATE telegram_album_members SET state = 'discarded'
WHERE channel_id = ? AND peer NOT LIKE 'telegram:-%' AND state IN ('collecting', 'sealed');

-- name: DiscardUnauthorizedTelegramAlbums :exec
UPDATE telegram_album_members SET state = 'discarded'
WHERE telegram_album_members.channel_id = @channel_id AND state IN ('collecting', 'sealed')
 AND NOT EXISTS(SELECT 1 FROM telegram_settings t
   WHERE t.channel_id = @channel_id
    AND substr(t.token, 1, instr(t.token, ':') - 1) = telegram_album_members.account_id
    AND instr(',' || replace(t.allowed_users, ' ', '') || ',', ',' || telegram_album_members.sender_id || ',') > 0);
