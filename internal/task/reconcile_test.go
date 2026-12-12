package task_test

import (
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserGetsOneRecoveryDecisionThenAttentionAfterRestart(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Do not abandon or poll the Task", tasksvc.StatusInProgress, "")
	sessionID := task.ResponsibleSessionID.Int64
	initial, err := q.GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(task.LastMilestoneAt + 100)
	settle := func(receipt string, at time.Time) {
		t.Helper()
		if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
			if _, err := q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{ID: receipt, Status: "done"}); err != nil {
				return err
			}
			return l.ReconcileReceipt(ctx, receipt, at.UnixMilli())
		}); err != nil {
			t.Fatal(err)
		}
	}

	// A decision that produces only text leaves exactly one recovery input.
	settle(initial.ID, now)
	recovery, err := q.GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil || recovery.ID == initial.ID {
		t.Fatalf("want a single new recovery decision: %+v, %v", recovery, err)
	}

	// Recreate the service: its budget must come from the actual receipt, not memory.
	svc = tasksvc.New(conn, nil)
	settle(recovery.ID, now.Add(time.Second))
	for _, elapsed := range []time.Duration{time.Minute, time.Hour, 24 * time.Hour} {
		if err := svc.ReconcileDue(ctx, now.Add(elapsed)); err != nil {
			t.Fatal(err)
		}
	}
	row := storedTask(t, q, task.ID)
	if row.AttentionReason != "recovery_exhausted" || row.NextCheckAt.Valid {
		t.Fatalf("the exhausted Task must wait for Owner attention: %+v", row)
	}
	var decisions int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE session_id = ? AND kind = 'task_wake'`, sessionID).Scan(&decisions); err != nil || decisions != 2 {
		t.Fatalf("want only start and one recovery decision, got %d, %v", decisions, err)
	}
}
