package task_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserDeliverySessionStaysLinkedAndTracksState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q, svc := openBoardTest(t)

	// Given an in_progress Task whose delivery Session has just been created.
	task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Deliver feature", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !task.ResponsibleSessionID.Valid {
		t.Fatalf("expected responsible session for in_progress Task: %+v", task)
	}
	deliveryID := task.ResponsibleSessionID.Int64

	// Then ListTaskSessions immediately includes the primary delivery Session as running.
	sessions, err := q.ListTaskSessions(ctx, task.ID)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != deliveryID || sessions[0].State != "running" {
		t.Fatalf("initial ListTaskSessions = %+v, %v; want session %d running", sessions, err, deliveryID)
	}

	// When the delivery Session is stopped and fenced.
	handled, err := svc.StopDeliverySession(ctx, "assignee", deliveryID)
	if err != nil || !handled {
		t.Fatalf("StopDeliverySession = %v, %v; want true, nil", handled, err)
	}
	stopped, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.ResponsibleSessionID.Valid {
		t.Fatalf("expected responsible_session_id cleared after stop: %+v", stopped)
	}

	// Then ListTaskSessions still retains the delivery Session and no longer reports running.
	sessions, err = q.ListTaskSessions(ctx, task.ID)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != deliveryID || sessions[0].State != "cancelled" {
		t.Fatalf("stopped ListTaskSessions = %+v, %v; want session %d cancelled", sessions, err, deliveryID)
	}

	// And when a top-level delivery Session's latest turn finishes as done, ListTaskSessions reports completed.
	task2, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Finish feature", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	delivery2ID := task2.ResponsibleSessionID.Int64
	boardExec(t, conn, `UPDATE submissions SET status = 'done' WHERE session_id = ?`, delivery2ID)
	sessions2, err := q.ListTaskSessions(ctx, task2.ID)
	if err != nil || len(sessions2) != 1 || sessions2[0].SessionID != delivery2ID || sessions2[0].State != "completed" {
		t.Fatalf("completed ListTaskSessions = %+v, %v; want session %d completed", sessions2, err, delivery2ID)
	}
}

func TestUserTaskNoticeFallbackAndTimelineVisibility(t *testing.T) {
	t.Parallel()

	triggerDecisionNotice := func(t *testing.T, conn *sql.DB, q *sqlc.Queries, svc *tasksvc.Service, task sqlc.Task) {
		t.Helper()
		ctx := t.Context()
		actor := scopedActor(ctx, t, q, task.ResponsibleSessionID.Int64)
		err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, ledger *tasksvc.Ledger) error {
			cur, err := q.GetTask(ctx, task.ID)
			if err != nil {
				return err
			}
			_, err = ledger.VerifyAcceptance(ctx, actor, db.SourceTask, cur, tasksvc.StatusInReview, "Ready for review", time.Now().UnixMilli())
			return err
		})
		if err != nil {
			t.Fatalf("VerifyAcceptance: %v", err)
		}
	}

	t.Run("manual task without primary target writes web main notice with session id", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		conn, q, svc := openBoardTest(t)

		// Given a manually created Task with no TaskCreationSource and no PrimaryNotificationTarget.
		task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "assignee", Title: "Manual web notice", Status: tasksvc.StatusInProgress, ReviewerKind: "owner",
		})
		if err != nil {
			t.Fatal(err)
		}
		deliveryID := task.ResponsibleSessionID.Int64

		// When a Task notice is enqueued.
		triggerDecisionNotice(t, conn, q, svc, task)

		// Then a Web Main notification is written with the Task key and session ID, and is visible in ListTimelineNotifications.
		wantPrefix := fmt.Sprintf("%s (session #%d): ", tasksvc.FormatKey(task.Number), deliveryID)
		var count int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel <> 'web'`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("channel outbox rows = %d, %v; want 0", count, err)
		}
		notes, err := q.ListTimelineNotifications(ctx, sqlc.ListTimelineNotificationsParams{
			BotID: "assignee", SessionID: 1, PageSize: 10,
		})
		if err != nil || len(notes) != 1 || !strings.HasPrefix(notes[0].Body, wantPrefix) {
			t.Fatalf("ListTimelineNotifications = %+v, %v; want 1 row starting with %q", notes, err, wantPrefix)
		}
	})

	t.Run("manual task with primary target writes channel outbox and web main notice", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		conn, q, svc := openBoardTest(t)

		// Given a Bot with a paired Telegram PrimaryNotificationTarget.
		if _, err := q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{
			BotID: "assignee", Token: "123:fixture", AllowedUsers: "42",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
			ID: "assignee", PrimaryNotificationTarget: sql.NullString{String: "123/telegram:42", Valid: true},
		}); err != nil {
			t.Fatal(err)
		}

		// And a manually created Task with no TaskCreationSource.
		task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "assignee", Title: "Manual channel notice", Status: tasksvc.StatusInProgress, ReviewerKind: "owner",
		})
		if err != nil {
			t.Fatal(err)
		}
		deliveryID := task.ResponsibleSessionID.Int64

		// When a Task notice is enqueued.
		triggerDecisionNotice(t, conn, q, svc, task)

		// Then both the channel outbox row (with accountId) and the Web Main timeline notification are written.
		wantPrefix := fmt.Sprintf("%s (session #%d): ", tasksvc.FormatKey(task.Number), deliveryID)
		var peer, channelCtx, body string
		if err := conn.QueryRowContext(ctx,
			`SELECT peer, channel_context, body FROM outbox_messages WHERE channel = 'telegram' AND status = 'pending' AND source_submission_id IS NULL`,
		).Scan(&peer, &channelCtx, &body); err != nil {
			t.Fatalf("missing channel outbox row: %v", err)
		}
		if peer != "telegram:42" || channelCtx != `{"accountId":"123"}` || !strings.HasPrefix(body, wantPrefix) {
			t.Fatalf("channel outbox = peer=%q ctx=%q body=%q; want peer=telegram:42 ctx={\"accountId\":\"123\"} prefix=%q", peer, channelCtx, body, wantPrefix)
		}
		notes, err := q.ListTimelineNotifications(ctx, sqlc.ListTimelineNotificationsParams{
			BotID: "assignee", SessionID: 1, PageSize: 10,
		})
		if err != nil || len(notes) != 1 || !strings.HasPrefix(notes[0].Body, wantPrefix) {
			t.Fatalf("ListTimelineNotifications = %+v, %v; want 1 row starting with %q", notes, err, wantPrefix)
		}
	})

	t.Run("revoked channel creation source does not fall back to primary target", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		conn, q, svc := openBoardTest(t)

		// Given a Bot with a PrimaryNotificationTarget and a Task created from a revoked channel submission.
		if _, err := q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{
			BotID: "assignee", Token: "123:fixture", AllowedUsers: "42",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
			ID: "assignee", PrimaryNotificationTarget: sql.NullString{String: "123/telegram:42", Valid: true},
		}); err != nil {
			t.Fatal(err)
		}
		task, err := svc.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "assignee", Title: "Revoked source notice", Status: tasksvc.StatusInProgress, ReviewerKind: "owner",
		})
		if err != nil {
			t.Fatal(err)
		}
		boardExec(t, conn, `INSERT INTO submissions (id, session_id, content, status, created_at, source, origin, channel_revoked)
			VALUES ('revoked-sub', 1, 'create', 'done', 1, 'user', 'telegram:42', 1)`)
		boardExec(t, conn, `INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
			VALUES ('assignee/revoked-new', 'assignee', 1, 'revoked-sub', 'new', json_object('id', ?))`, task.ID)

		// When a Task notice is enqueued.
		triggerDecisionNotice(t, conn, q, svc, task)

		// Then no channel or web outbox notification is written.
		var total int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages`).Scan(&total); err != nil || total != 0 {
			t.Fatalf("outbox_messages count = %d, %v; want 0 for revoked creation source", total, err)
		}
	})
}
