package task_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestIdentityBaselineAcceptanceAndConflictGuards(t *testing.T) {
	conn, q, svc := openBoardTest(t)

	t.Run("automation source on owner main keeps close contract without steering or workdir manager role", func(t *testing.T) {
		ctx := t.Context()
		task := createBoardTestTask(t, svc, "Review acceptance source", "in_progress")
		mainConv, err := q.GetSession(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		actor := botForInput(ctx, t, q, mainConv, sqlc.Submission{ID: "auto-run-1"})
		if role, err := tasksvc.CanAct(ctx, q, actor, db.SourceAutomation, task); err != nil || role != tasksvc.RoleNone {
			t.Fatalf("CanAct(SourceAutomation) = %v, %v; want RoleNone, nil", role, err)
		}
		if _, err := actor.WorkdirAccess(ctx, q, db.SourceAutomation, task); !errors.Is(err, tasksvc.ErrForbidden) {
			t.Fatalf("WorkdirAccess(SourceAutomation) err = %v, want ErrForbidden", err)
		}
		ledger := tasksvc.NewLedger(q)
		closed, err := ledger.TransitionStatus(ctx, actor, db.SourceAutomation, task, tasksvc.StatusDone, "verified by main automation", 100)
		if err != nil || closed.Status != tasksvc.StatusDone {
			t.Fatalf("TransitionStatus(done, SourceAutomation) = %+v, %v; want done", closed, err)
		}
	})

	t.Run("conflicting cross-project references do not escalate or leak side effects", func(t *testing.T) {
		ctx := t.Context()
		boardExec(t, conn, `INSERT OR IGNORE INTO bots (id, name, model_provider, model_id, created_at) VALUES ('coordinator', 'Coordinator', '', '', 1)`)
		boardExec(t, conn, `INSERT OR IGNORE INTO bots (id, name, model_provider, model_id, created_at) VALUES ('other', 'OtherBot', '', '', 1)`)
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			`PRAGMA defer_foreign_keys = ON`,
			`INSERT INTO sessions (id, bot_id, project_id, channel_key, title, created_at) VALUES
				(101, 'coordinator', 'proj-alpha', 'project:proj-alpha', 'Alpha Main', 1),
				(102, 'coordinator', 'proj-beta', 'project:proj-beta', 'Beta Main', 1),
				(103, 'assignee', 'proj-beta', 'chat:beta-work', 'Beta Work', 1),
				(104, 'assignee', 'proj-alpha', 'chat:alpha-work', 'Alpha Work', 1),
				(105, 'other', 'proj-beta', 'chat:beta-child', 'Beta Child', 1)`,
			`INSERT INTO projects (id, name, instructions, main_session_id, workdir, creation_hash, created_at, updated_at) VALUES
				('proj-alpha', 'Alpha', '', 101, '{"runnerId":"local","path":""}', X'', 1, 1),
				('proj-beta', 'Beta', '', 102, '{"runnerId":"local","path":""}', X'', 1, 1)`,
			`UPDATE sessions SET parent_id = 104 WHERE id = 105`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				t.Fatalf("execute %s: %v", stmt, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		taskID := "task-alpha-conflict"
		boardExec(t, conn, `INSERT INTO tasks (id, number, project_id, assignee_bot_id, title, status, generation, responsible_session_id, runner_id, cwd, creator_kind, creator_id, created_at, updated_at)
			VALUES (?, 9001, 'proj-alpha', 'assignee', 'Alpha Task', 'in_progress', 2, 103, 'local', '/tmp/a', 'owner', '', 1, 1)`, taskID)
		boardExec(t, conn, `INSERT INTO submissions (id, session_id, source, content, status, created_at) VALUES
			('sub-beta-old', 105, 'task', 'old work', 'pending', 1),
			('sub-beta-cur', 103, 'task', 'cur work', 'pending', 2)`)
		boardExec(t, conn, `INSERT INTO task_inputs (submission_id, task_id, generation) VALUES
			('sub-beta-old', ?, 1),
			('sub-beta-cur', ?, 2)`, taskID, taskID)

		// OwnershipOf and OwnerMain resolve strictly to proj-alpha's Main (101), not proj-beta's (102).
		taskRow, err := q.GetTask(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		own := tasksvc.OwnershipOf(taskRow)
		if own.ProjectID != "proj-alpha" || own.OwnerBotID != "coordinator" || own.ExecutorBotID != "assignee" {
			t.Fatalf("OwnershipOf = %+v", own)
		}
		ownerMainID, err := tasksvc.OwnerMain(ctx, q, taskRow)
		if err != nil || ownerMainID != 101 {
			t.Fatalf("OwnerMain = %d, %v; want 101, nil", ownerMainID, err)
		}

		// 1. Cross-project responsible session must NOT be in task scope sessions.
		scopeIDs, err := q.ListTaskScopeSessions(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range scopeIDs {
			if id == 103 || id == 105 {
				t.Errorf("ListTaskScopeSessions leaked cross-project session %d: %v", id, scopeIDs)
			}
		}

		// 2. StopSupersededTaskInputs must NOT stop a pending submission in another project.
		n, err := q.StopSupersededTaskInputs(ctx, sqlc.StopSupersededTaskInputsParams{Now: sql.NullInt64{Int64: 99, Valid: true}, TaskID: taskID})
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("StopSupersededTaskInputs stopped %d cross-project rows, want 0", n)
		}

		// 3. SessionDeliveryTask must NOT attach cross-project child (105) or cross-project session (103) to alpha task.
		for _, sid := range []int64{103, 105} {
			if _, err := q.SessionDeliveryTask(ctx, sid); !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("SessionDeliveryTask(%d) err = %v, want sql.ErrNoRows", sid, err)
			}
		}

		// 4. ActiveTaskInput must reject cross-project submission.
		if _, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: "sub-beta-cur", SessionID: 103}); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("ActiveTaskInput on cross-project submission err = %v, want sql.ErrNoRows", err)
		}

		// 5. Even when session 103 is idle, SetWorkdir must refuse to mutate a cross-project responsible_session_id.
		boardExec(t, conn, `UPDATE submissions SET status = 'done', settled_at = 5 WHERE id = 'sub-beta-cur'`)
		ledger := tasksvc.NewLedger(q)
		_, err = ledger.SetWorkdir(ctx, tasksvc.Owner, db.SourceUser, taskRow, tasksvc.WorkdirChange{
			RunnerID: "local",
			Path:     "/tmp/mutated",
		}, 200)
		if !errors.Is(err, tasksvc.ErrConflict) {
			t.Errorf("SetWorkdir on idle cross-project responsible_session_id err = %v, want ErrConflict", err)
		}
		betaSess, err := q.GetSession(ctx, 103)
		if err != nil {
			t.Fatal(err)
		}
		if betaSess.Cwd == "/tmp/mutated" {
			t.Errorf("SetWorkdir mutated cross-project session 103 cwd to %q", betaSess.Cwd)
		}
	})
}
