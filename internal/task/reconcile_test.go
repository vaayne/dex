package task_test

import (
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserSeesOnlyCurrentTaskWorkWithoutDuplicateCounts(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	row := createBoardTestTask(t, svc, "Verify the job", tasksvc.StatusInProgress)
	initial, err := q.GetUnadmittedTaskWake(ctx, row.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	boardExec(t, conn, `UPDATE submissions SET admitted_at = 10 WHERE id = ?`, initial.ID)
	boardExec(t, conn, `INSERT INTO submissions (user_id, id, session_id, content, status, created_at) VALUES
		('owner', 'queued', ?, '', 'pending', 10), ('owner', 'old', ?, '', 'pending', 10)`, initial.SessionID, initial.SessionID)
	if err := tasksvc.BindInput(ctx, q, "queued"); err != nil {
		t.Fatal(err)
	}
	boardExec(t, conn, `INSERT INTO task_inputs (submission_id, task_id, generation, user_id) VALUES ('old', ?, ?, 'owner')`, row.ID, row.Generation-1)
	for _, source := range []string{initial.ID, "queued", "old"} {
		boardExec(t, conn, `INSERT INTO monitors
			(id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth, due_at, time_zone, prompt,
			 state, created_at, updated_at, wake, label, command, cwd, output_path, pid, pgid, process_started_at, kind)
			VALUES (?, ?, ?, ?, ?, ?, 0, 20, 'UTC', '', 'running', 10, 10, 'exit', '', '', '', '', 0, 0, 10, 'command')`,
			source+"-cmd", source+"-cmd", row.AssigneeBotID, initial.SessionID, source, source)
		if _, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{ID: source, OperationKey: source, BotID: row.AssigneeBotID,
			SessionID: initial.SessionID, RootRequestID: source, SourceSubmissionID: source, ChainDepth: 1,
			WaitFor: 1, Prompt: "Review", CheckEnv: "{}", MaxRuns: 1, CreatedAt: 10, UpdatedAt: 10}); err != nil {
			t.Fatal(err)
		}
	}
	card, err := svc.Detail(ctx, row.ID)
	if err != nil || card.Decisions != 1 || card.Queued != 1 || card.Processes != 2 || card.Monitors != 2 || len(card.Blockers) != 2 || card.State(card.Task) != "deciding" {
		t.Fatalf("the Board must count each current effect once and ignore old receipts: %+v, %v", card.Work, err)
	}

	// Once active work settles, the queued input still takes priority over waits.
	boardExec(t, conn, "UPDATE monitors SET state='cancelled' WHERE kind='command'")
	boardExec(t, conn, "UPDATE submissions SET status='done' WHERE id=?", initial.ID)
	boardExec(t, conn, `INSERT INTO submissions (user_id, id, session_id, content, status, created_at,admitted_at) VALUES ('owner', 'worker',3,'','pending',10,10)`)
	boardExec(t, conn, `INSERT INTO task_inputs (submission_id, task_id, generation, user_id) VALUES ('worker', ?, ?, 'owner')`, row.ID, row.Generation)
	card, err = svc.Detail(ctx, row.ID)
	if err != nil || card.Workers != 1 || card.State(card.Task) != "working" {
		t.Fatalf("wait hid child: %+v, %v", card.Work, err)
	}
	boardExec(t, conn, "UPDATE submissions SET status='done' WHERE id='worker'")
	card, err = svc.Detail(ctx, row.ID)
	if err != nil || card.State(card.Task) != "queued" {
		t.Fatalf("queue hidden: %+v, %v", card.Work, err)
	}
	boardExec(t, conn, "UPDATE submissions SET status='done' WHERE id='queued'")
	card, err = svc.Detail(ctx, row.ID)
	if err != nil || card.State(card.Task) != "waiting" {
		t.Fatalf("missing wait: %+v, %v", card.Work, err)
	}
}
