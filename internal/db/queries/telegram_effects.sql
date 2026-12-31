-- name: GetTelegramEffect :one
SELECT * FROM telegram_effects WHERE operation_key=?;

-- name: CreateTelegramEffect :execrows
INSERT INTO telegram_effects(operation_key,channel_id,account_id,sender_id,peer,source_key,kind,input_json,state,created_at)
SELECT @operation_key,t.channel_id,@account_id,@sender_id,@peer,@source_key,@kind,@input_json,'ready',@created_at
FROM telegram_settings t
WHERE t.channel_id=@channel_id
AND substr(t.token,1,instr(t.token,':')-1)=@account_id
AND instr(','||replace(t.allowed_users,' ','')||',',','||@sender_id||',')>0
ON CONFLICT DO NOTHING;

-- name: StartTelegramEffect :execrows
UPDATE telegram_effects SET state='processing' WHERE operation_key=? AND state='ready';

-- name: CompleteTelegramEffect :execrows
UPDATE telegram_effects SET state=@state,text=@text,body=@body,name=@name,result_json=@result_json,error=@error
WHERE operation_key=@operation_key AND state='processing';

-- name: MarkTelegramEffectUnknown :exec
UPDATE telegram_effects SET state='unknown',error='remote outcome unknown; automatic retry is disabled'
WHERE operation_key=? AND state='processing';

-- name: ClearTelegramEffectInput :exec
UPDATE telegram_effects SET input_json='{}',body=NULL WHERE operation_key=?;

-- name: ListDiscardedTelegramEffectInputs :many
SELECT operation_key,input_json,source_key FROM telegram_effects
WHERE channel_id=? AND state='discarded' AND input_json<>'{}';

-- name: DiscardTelegramInputEffects :exec
UPDATE telegram_effects SET state='discarded',body=NULL
WHERE channel_id=? AND (input_json<>'{}' OR body IS NOT NULL OR state IN ('ready','processing'));
