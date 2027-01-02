package session

import (
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func identityProject(t *testing.T, r *nativeTest, id, name string, hash byte) sqlc.Project {
	t.Helper()
	ctx := t.Context()
	if err := r.q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "coordinator", Name: "Coordinator", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := r.q.WithTx(tx)
	main, err := q.CreateProjectMain(ctx, sqlc.CreateProjectMainParams{
		ProjectID: sql.NullString{String: id, Valid: true}, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := q.CreateProject(ctx, sqlc.CreateProjectParams{
		ID: id, Name: name, MainSessionID: main, CreationHash: []byte{hash}, Now: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return project
}

func TestProjectQueueCompactUsesWorkSource(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	project := identityProject(t, r, "proj-compact", "Compact Project", 7)
	var sessionID int64
	if err := r.conn.QueryRowContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, project_id, created_at, execution_id)
		VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), 'coordinator', 'chat:proj-compact', ?, 1, 7001) RETURNING id`,
		project.ID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "proj-compact-source", SessionID: sessionID, Content: "request", Attachments: "null",
		Origin: "web", Source: db.SourceUser, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	call := engine.TaskContext{
		BotID: "coordinator", ConversationID: 7001, SourceRequestID: "proj-compact-source", Key: "coordinator/compact-proj",
	}
	if _, err := r.service.ToolSessionCompact(ctx, call, CompactArgs{Instructions: "keep the plan"}); err != nil {
		t.Fatalf("Project queueCompact: %v", err)
	}
	rows, err := r.q.ListSessionActions(ctx, sessionID)
	if err != nil || len(rows) != 1 || rows[0].Action != actionCompact {
		t.Fatalf("Project queued actions = %+v, %v", rows, err)
	}
	if _, err := r.service.ToolSessionCompact(ctx, call, CompactArgs{Instructions: " keep the plan "}); err != nil {
		t.Fatalf("replay queueCompact: %v", err)
	}
	if _, err := r.service.ToolSessionCompact(ctx, call, CompactArgs{Instructions: "different"}); !errors.Is(err, ErrOperationID) {
		t.Fatalf("different instructions = %v, want ErrOperationID", err)
	}
}

func TestToolSessionStopTimelineUsesCallerOwnerIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	tasks := tasksvc.New(r.conn, nil)
	r.service.ConfigureTasks(tasks)
	project := identityProject(t, r, "proj-stop", "Stop Project", 8)
	const profileBot = "profile-src"
	if err := r.q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: profileBot, Name: profileBot, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	const callerExec = 8001
	callerID := project.MainSessionID
	if _, err := r.conn.ExecContext(ctx, `UPDATE sessions SET execution_id = ? WHERE id = ?`, callerExec, callerID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `INSERT INTO session_storage(session_id, storage_key, project_id) VALUES (?, ?, ?)`,
		callerID, profileBot, project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "proj-stop-source", SessionID: callerID, Content: "stop the task", Attachments: "null",
		Origin: "web", Source: db.SourceUser, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	var targetID int64
	if err := r.conn.QueryRowContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, project_id, created_at)
		VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), 'coordinator', 'chat:proj-stop-target', ?, 1) RETURNING id`,
		project.ID).Scan(&targetID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `INSERT INTO tasks (id, assignee_bot_id, title, created_at, updated_at, number, status, creator_kind, creator_id, project_id, owner_bot_id, responsible_session_id)
		VALUES ('task-stop-proj', 'coordinator', 'Work', 1, 1, 1, 'in_progress', 'owner', 'owner', ?, NULL, ?)`,
		project.ID, targetID); err != nil {
		t.Fatal(err)
	}
	call := engine.TaskContext{
		BotID: profileBot, ConversationID: callerExec, SourceRequestID: "proj-stop-source", Key: profileBot + "/stop-proj",
	}
	if _, err := r.service.ToolSessionStop(ctx, call, StopArgs{Session: strconv.FormatInt(targetID, 10)}); err != nil {
		t.Fatalf("Project ToolSessionStop through profile identity: %v", err)
	}
	var actorKind, actorBot string
	if err := r.conn.QueryRowContext(ctx,
		`SELECT actor_kind, actor_bot_id FROM task_entries WHERE task_id = 'task-stop-proj' AND content = 'Task stopped'`,
	).Scan(&actorKind, &actorBot); err != nil {
		t.Fatal(err)
	}
	if actorKind != "bot" || actorBot != "coordinator" {
		t.Fatalf("stop timeline actor = (%q, %q), want (\"bot\", \"coordinator\")", actorKind, actorBot)
	}
	prior, err := r.q.GetOperation(ctx, call.Key)
	if err != nil {
		t.Fatal(err)
	}
	if prior.BotID != profileBot || prior.SessionID != targetID || prior.Action != "stop" {
		t.Fatalf("operation identity = %+v, want profile namespace %q", prior, profileBot)
	}
}
