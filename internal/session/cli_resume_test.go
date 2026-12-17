package session

import (
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskWaitsForCLIWithoutStalling(t *testing.T) {
	ctx := t.Context()
	r := startNative(t, "echo")
	taskParent(t, r)
	tasks := tasksvc.New(r.conn, nil)
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Check", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := r.q.GetUnadmittedTaskWake(ctx, task.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.conn.ExecContext(ctx, "UPDATE submissions SET admitted_at=1 WHERE id=?", sub.ID); err != nil {
		t.Fatal(err)
	}
	if err = r.q.ClaimCliAttempt(ctx, sqlc.ClaimCliAttemptParams{SubmissionID: sub.ID}); err != nil {
		t.Fatal(err)
	}
	if err = cliWrite(r.q.SetCliResume(ctx, sqlc.SetCliResumeParams{SubmissionID: sub.ID, Next: "waiting"})); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(3 * time.Hour)
	if err = tasks.ReconcileDue(ctx, later); err != nil {
		t.Fatal(err)
	}
	current, err := r.q.GetTask(ctx, task.ID)
	if err != nil || current.AttentionReason != "" || current.NextCheckAt.Int64 <= later.UnixMilli() {
		t.Fatal(current, err)
	}

	// A later Task generation cannot consume the old turn's marker.
	if _, err = r.conn.ExecContext(ctx, "UPDATE tasks SET generation=generation+1 WHERE id=?", task.ID); err != nil {
		t.Fatal(err)
	}
	conv, err := r.q.GetSession(ctx, sub.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.service.changeCLIResume(ctx, cliTurn{session: conv}, engine.CLIRequest{RequestID: sub.ID}, "waiting", ""); err == nil {
		t.Fatal("superseded Task resumed")
	}
}
