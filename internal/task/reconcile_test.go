package task_test

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/notify"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserDoesNotReceiveStaleAttentionAfterQuietHours(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"resume", "complete"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			conn, q, svc := openBoardTest(t)
			ctx := t.Context()
			at := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
			end := at.Add(7 * time.Hour).UnixMilli()
			if err := q.SetQuietHours(ctx, sqlc.SetQuietHoursParams{QuietHoursStart: "00:00", QuietHoursEnd: "08:00", QuietHoursTimezone: "UTC"}); err != nil {
				t.Fatal(err)
			}
			boardExec(t, conn, `INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('assignee','123:fixture','42');
			INSERT INTO submissions (id,session_id,content,origin,source,status,created_at,channel_context)
			VALUES ('owner-route',1,'verify fixture','telegram:42','user','done',1,'{"accountId":"123"}')`)
			row := createBoardTestTask(t, svc, "Verify stale attention", tasksvc.StatusInProgress, "")
			boardExec(t, conn, `INSERT INTO operations (key,bot_id,session_id,source_request_id,action,result)
			VALUES ('assignee/new','assignee',1,'owner-route','new',json_object('id',?))`, row.ID)
			const peer = "telegram:42"
			if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, _ *tasksvc.Ledger) error {
				for _, id := range []string{"frozen", "final"} {
					msg := notify.Message{ID: id, EventID: id, BotID: "assignee", SessionID: 1, Peer: peer, Body: id, Kind: "proactive", Now: at, Deferrable: true, ChannelContext: `{"accountId":"123"}`,
						SourceSubmissionID: sql.NullString{String: "owner-route", Valid: true}}
					if id == "frozen" {
						msg.TopicKey = "task-progress:" + row.ID
					}
					if _, err := notify.EnqueueInTx(ctx, q, msg); err != nil {
						return err
					}
				}
				_, err := q.FreezeOutboxMessage(ctx, sqlc.FreezeOutboxMessageParams{ID: "frozen", RenderedMessage: "already frozen"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
					wake, err := q.GetUnadmittedTaskWake(ctx, row.ResponsibleSessionID.Int64)
					if err != nil {
						return err
					}
					if _, err := q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{ID: wake.ID, Status: "done"}); err != nil {
						return err
					}
					_, err = l.ReconcileReceipt(ctx, wake.ID, at.UnixMilli())
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			var wakeID string
			if err := conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = 1 AND source = 'wake' AND id LIKE ?`,
				tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
				t.Fatalf("missing Main attention wake: %v", err)
			}
			if err := commitLedger(ctx, t, conn, svc, func(_ *sqlc.Queries, l *tasksvc.Ledger) error {
				return l.FallbackAttentionNotice(ctx, wakeID, "done", "Needs owner review", at.UnixMilli())
			}); err != nil {
				t.Fatal(err)
			}
			var status string
			var deliverAfter int64
			if err := conn.QueryRowContext(ctx, `SELECT status, deliver_after FROM outbox_messages WHERE topic_key=? AND id NOT IN ('frozen','final')`, "task-progress:"+row.ID).Scan(&status, &deliverAfter); err != nil || status != "pending" || deliverAfter != end {
				t.Fatalf("attention did not defer until quiet hours ended: %s, %d, %v", status, deliverAfter, err)
			}
			params := tasksvc.UpdateParams{DeliveryAction: "resume"}
			if action == "complete" {
				params = tasksvc.UpdateParams{Status: new(tasksvc.StatusDone)}
			}
			if _, err := svc.UpdateTask(ctx, row.ID, params); err != nil {
				t.Fatal(err)
			}
			pending, err := q.ListPendingOutboxMessages(ctx, sqlc.ListPendingOutboxMessagesParams{BotID: "assignee", Channel: sql.NullString{String: "telegram", Valid: true}, Now: end})
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, 0, len(pending))
			for _, msg := range pending {
				ids = append(ids, msg.ID)
			}
			if !slices.Equal(ids, []string{"frozen", "final"}) {
				t.Fatalf("quiet hours flush lost valid notices or included obsolete Attention: %v", ids)
			}
		})
	}
}

func TestUserSeesOnlyCurrentTaskWorkWithoutDuplicateCounts(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	row := createBoardTestTask(t, svc, "Verify the job", tasksvc.StatusInProgress, "")
	initial, err := q.GetUnadmittedTaskWake(ctx, row.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	boardExec(t, conn, `UPDATE submissions SET admitted_at = 10 WHERE id = ?`, initial.ID)
	boardExec(t, conn, `INSERT INTO submissions (id, session_id, content, status, created_at) VALUES
		('queued', ?, '', 'pending', 10), ('old', ?, '', 'pending', 10)`, initial.SessionID, initial.SessionID)
	if err := tasksvc.BindInput(ctx, q, "queued"); err != nil {
		t.Fatal(err)
	}
	boardExec(t, conn, `INSERT INTO task_inputs (submission_id, task_id, generation) VALUES ('old', ?, ?)`, row.ID, row.Generation-1)
	for _, source := range []string{initial.ID, "queued", "old"} {
		boardExec(t, conn, `INSERT INTO monitors
			(id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth, due_at, time_zone, prompt,
			 state, created_at, updated_at, wake, label, command, cwd, output_path, pid, pgid, process_started_at, kind)
			VALUES (?, ?, ?, ?, ?, ?, 0, 20, 'UTC', '', 'running', 10, 10, 'exit', '', '', '', '', 0, 0, 10, 'command')`,
			source+"-cmd", source+"-cmd", row.AssigneeBotID, initial.SessionID, source, source)
		if _, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{ID: source, OperationKey: source, BotID: row.AssigneeBotID,
			SessionID: initial.SessionID, RootRequestID: source, SourceSubmissionID: source, ChainDepth: 1,
			CheckEnv: "{}", MaxRuns: 1, DueAt: 20, CreatedAt: 10, UpdatedAt: 10}); err != nil {
			t.Fatal(err)
		}
	}
	card, err := svc.Detail(ctx, row.ID)
	if err != nil || card.Decisions != 1 || card.Queued != 1 || card.Processes != 2 || card.Monitors != 2 || card.State(card.Task) != "deciding" {
		t.Fatalf("the Board must count each current effect once and ignore old receipts: %+v, %v", card.Work, err)
	}
}
