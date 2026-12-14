-- +goose Up
-- 1. Purge legacy retired-telegram sessions so queries no longer carry compatibility filters.
DELETE FROM question_messages WHERE question_id IN (SELECT id FROM questions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM questions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM outbox_files WHERE outbox_id IN (SELECT id FROM outbox_messages WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM outbox_messages WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%')
    OR source_submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM monitors WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%')
    OR source_submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'))
    OR root_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM background_commands WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%')
    OR source_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM acp_attempts WHERE submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM acp_bindings WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM main_turn_stops WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM telegram_queue_acknowledgements WHERE submission_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM operations WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%')
    OR source_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
UPDATE sessions SET parent_id = NULL WHERE parent_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
UPDATE sessions SET forked_from = NULL WHERE forked_from IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
UPDATE submissions SET parent_request_id = NULL WHERE parent_request_id IN (SELECT id FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%'));
DELETE FROM submissions WHERE session_id IN (SELECT id FROM sessions WHERE channel_key LIKE 'retired-telegram:%');
DELETE FROM sessions WHERE channel_key LIKE 'retired-telegram:%';

-- +goose Down
-- Deleted legacy retired-telegram sessions cannot be restored.
SELECT 1;
