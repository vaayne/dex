-- name: AllocateTaskNumber :one
INSERT INTO task_numbers DEFAULT VALUES RETURNING number;

-- name: GetActiveTaskAssignee :one
SELECT id FROM bots WHERE id = ?;

-- name: CreateTask :one
INSERT INTO tasks (id, assignee_bot_id, title, created_at, updated_at, number, status,
  creator_kind, creator_id, project_id, owner_bot_id, runner_id, cwd)
VALUES (@id, @bot_id, @title, @at, @at, @number, @status,
  @creator_kind, @creator_id, @project_id, @owner_bot_id, @runner_id, @cwd)
RETURNING *;

-- name: SetTaskWorkdir :one
UPDATE tasks SET runner_id = @runner_id, cwd = @cwd,
  revision = revision + 1, updated_at = max(updated_at, CAST(@at AS INTEGER))
WHERE id = @id AND revision = @revision
RETURNING *;

-- name: PinTaskWorkdir :one
UPDATE tasks SET runner_id = @runner_id, cwd = @cwd
WHERE id = @id AND runner_id = ''
RETURNING *;

-- name: CountTaskSessions :one
SELECT count(*) FROM task_sessions WHERE task_id = ?;

-- name: GetAssignedTask :one
SELECT t.* FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE t.id = @id AND t.assignee_bot_id = @bot_id;

-- name: GetTask :one
SELECT t.* FROM tasks t JOIN bots a ON a.id = t.assignee_bot_id
WHERE t.id = ?;

-- name: LockTaskWriter :exec
-- Take the SQLite writer before reading state to avoid promoting a stale read snapshot.
UPDATE tasks SET revision = revision WHERE 0;

-- name: AdvanceTask :one
UPDATE tasks SET next_entry_seq = next_entry_seq + 1, revision = revision + 1,
  updated_at = max(updated_at, CAST(@at AS INTEGER)), status = @status, title = @title
WHERE id = @id AND revision = @revision
RETURNING *;

-- name: InsertTaskEntry :one
INSERT INTO task_entries (task_id, seq, kind, actor_kind, actor_bot_id, actor_execution_id,
  trust, event_id, meta_json, content, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetTaskEntry :one
SELECT * FROM task_entries WHERE task_id = ? AND seq = ?;

-- name: GetTaskEntryByID :one
SELECT e.* FROM task_entries e WHERE e.id = ? AND e.task_id = ? AND e.kind <> 'tombstone'
AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
    AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = e.seq);

-- name: TaskForInput :one
SELECT task_id FROM task_inputs WHERE submission_id = ?;

-- name: ListTaskQuestions :many
SELECT q.* FROM questions q
JOIN sessions c ON c.id = q.session_id
JOIN task_inputs i ON i.submission_id = q.source_submission_id
JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
JOIN submissions s ON s.id = q.source_submission_id
WHERE i.task_id = @task_id AND c.project_id IS t.project_id
    AND q.status = 'open' AND s.status = 'done'
ORDER BY q.rowid;

-- name: ConsumeTaskQuestion :execrows
UPDATE questions SET status = 'consumed', settled_at = @now
WHERE questions.id = @id AND questions.status = 'open' AND questions.action IS NULL
  AND EXISTS (
    SELECT 1 FROM task_inputs i
    JOIN tasks t ON t.id = i.task_id
    JOIN sessions c ON c.id = questions.session_id
    WHERE i.submission_id = questions.source_submission_id
      AND i.task_id = @task_id AND i.generation = @generation
      AND c.project_id IS t.project_id
  );

-- name: TaskForQuestion :one
SELECT i.task_id FROM task_inputs i JOIN questions q ON q.source_submission_id = i.submission_id
WHERE q.id = @question_id AND q.session_id = @session_id;

-- name: GetTaskGoal :one
SELECT CAST(coalesce((SELECT e.content FROM task_entries e
  WHERE e.task_id = @task_id AND e.seq = 1 AND e.kind = 'brief'
    AND NOT EXISTS (SELECT 1 FROM task_entries r WHERE r.task_id = e.task_id AND r.kind = 'tombstone'
      AND CAST(json_extract(r.meta_json, '$.targetSeq') AS INTEGER) = 1)), '') AS TEXT);
