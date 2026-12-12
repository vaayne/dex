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
			INSERT INTO submissions (id,session_id,content,origin,producer,kind,status,created_at,reply_channel,reply_peer,channel_context)
			VALUES ('owner-route',1,'verify fixture','telegram:42','user','message','done',1,'telegram','42','{"accountId":"123"}')`)
			row := createBoardTestTask(t, svc, "Verify stale attention", tasksvc.StatusInProgress, "")
			boardExec(t, conn, `UPDATE tasks SET owner_grant_ref='submission:owner-route' WHERE id=?`, row.ID)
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
					return l.ReconcileReceipt(ctx, wake.ID, at.UnixMilli())
				}); err != nil {
					t.Fatal(err)
				}
			}
			attention := storedTask(t, q, row.ID)
			var status string
			var deliverAfter int64
			if err := conn.QueryRowContext(ctx, `SELECT status, deliver_after FROM outbox_messages WHERE id=?`, attention.NoticeID).Scan(&status, &deliverAfter); err != nil || status != "pending" || deliverAfter != end {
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
