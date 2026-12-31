-- name: GetQuestionByOperation :one
SELECT * FROM questions WHERE tool_operation_key = ?;

-- name: CreateQuestion :exec
INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, created_at,
    action, action_bot_id, approve_text, approval)
VALUES (@id, @bot_id, @session_id, @source_submission_id, @tool_operation_key, @text, @options_json, 'open', @created_at,
    @action, @action_bot_id, @approve_text, @approval);

-- name: GetCurrentQuestion :one
-- The question that waits for the user, or whose answer waits in the queue.
SELECT * FROM questions WHERE session_id = ? AND status IN ('open', 'answered')
ORDER BY rowid DESC LIMIT 1;

-- name: ListCurrentQuestions :many
-- Match the Bot and cross-Bot children in ListSessionSummaries.
SELECT sqlc.embed(q), a.content AS answer_content FROM questions q
LEFT JOIN submissions a ON a.id = q.answer_submission_id
JOIN sessions c ON c.id = q.session_id
LEFT JOIN sessions p ON p.id = c.parent_id
WHERE (CAST(@all_bots AS INTEGER) = 1 OR q.bot_id = @bot_id OR p.bot_id = @bot_id)
  AND q.status IN ('open', 'answered');

-- name: GetQuestion :one
SELECT * FROM questions WHERE id = ?;

-- name: GetQuestionByAnswer :one
SELECT * FROM questions WHERE answer_submission_id = ?;

-- name: GetQuestionBySource :one
SELECT * FROM questions WHERE source_submission_id = ? ORDER BY rowid LIMIT 1;

-- name: AnswerQuestion :execrows
-- Only an open question of this bot and session accepts an answer. The outcome is the
-- decision of an action question; control decides it in the same transaction.
UPDATE questions SET status = 'answered', answer_submission_id = @submission_id, outcome = @outcome
WHERE id = @id AND bot_id = @bot_id AND session_id = @session_id AND status = 'open';

-- name: ConsumeQuestion :exec
UPDATE questions SET status = 'consumed', settled_at = @now
WHERE answer_submission_id = @submission_id AND status = 'answered';

-- name: ReopenQuestion :execrows
-- The withdrawn answer ID stays, so the withdrawn text can drop the question wrapper again.
-- A decided action question never opens again: its action ran or was refused for good, so it
-- closes instead.
UPDATE questions SET
    status = CASE WHEN outcome IS NULL THEN 'open' ELSE 'consumed' END,
    settled_at = CASE WHEN outcome IS NULL THEN settled_at ELSE CAST(unixepoch('subsec') * 1000 AS INTEGER) END
WHERE answer_submission_id = @submission_id AND status = 'answered';

-- name: DismissQuestions :exec
-- Stop and Clear close the question and an answer that never ran.
UPDATE questions SET status = 'dismissed', settled_at = @now
WHERE session_id = @session_id AND status IN ('open', 'answered');

-- name: AddQuestionMessage :exec
INSERT OR IGNORE INTO question_messages (bot_id, peer, remote_id, question_id) VALUES (?, ?, ?, ?);

-- name: GetQuestionByMessage :one
SELECT question_id FROM question_messages WHERE bot_id = ? AND peer = ? AND remote_id = ?;

-- name: ListBoardQuestions :many
-- Resolve the same responsible ancestor or managed fork as SessionDeliveryTask
-- for all open questions in a single read.
WITH RECURSIVE line(question_id, id, parent_id) AS (
    SELECT q.id AS question_id, c.id AS id, c.parent_id FROM questions q JOIN sessions c ON c.id = q.session_id WHERE q.status = 'open'
    UNION ALL
    SELECT l.question_id, p.id, p.parent_id FROM sessions p JOIN line l ON p.id = l.parent_id
), scope AS (
    SELECT l.question_id, t.id AS task_id, 0 AS priority FROM line l JOIN tasks t ON t.responsible_session_id = l.id
    UNION ALL
    SELECT l.question_id, i.task_id, 1 FROM line l JOIN submissions s ON s.session_id = l.id
    JOIN task_inputs i ON i.submission_id = s.id
    JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
    WHERE s.session_sender_id IS NOT NULL AND t.responsible_session_id IS NOT NULL
)
SELECT sqlc.embed(q), t.number AS task_number, t.title AS task_title FROM questions q
LEFT JOIN tasks t ON t.id = (SELECT task_id FROM scope WHERE question_id = q.id ORDER BY priority LIMIT 1)
WHERE q.status = 'open';

-- name: SetSummaryOutcome :execrows
-- Replace the conservative receipt only after the one permitted file operation.
UPDATE questions SET outcome = @outcome
WHERE id = @id AND action = 'share_memory' AND status = 'answered'
    AND answer_submission_id = @submission_id AND outcome = @expected;

-- name: SetSummaryAnswer :execrows
UPDATE submissions SET content = @content
WHERE id = @id AND status = 'pending' AND admitted_at IS NULL AND content = @expected;
