package session

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserAttentionWakeFallbackNotifiesOnlyWhenUnresolved(t *testing.T) {
	t.Parallel()

	t.Run("done without resume sends truncated diagnosis", func(t *testing.T) {
		t.Parallel()
		r := startNative(t, "echo")
		ctx := t.Context()
		tasks := tasksvc.New(r.conn, r.service.WakeSession)
		r.service.ConfigureTasks(tasks)

		mainConv, err := r.service.Main(ctx, "bot")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: "owner-sub", SessionID: mainConv.ID, Content: "Do work", Attachments: "null",
			Origin: "web", Source: db.SourceUser, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		row, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "bot", Title: "Needs triage", Status: tasksvc.StatusInProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(ctx, `INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
			VALUES ('bot/new', 'bot', ?, 'owner-sub', 'new', json_object('id', ?))`, mainConv.ID, row.ID); err != nil {
			t.Fatal(err)
		}
		if err := tasks.ReconcileDue(ctx, time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		var wakeID string
		if err := r.conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainConv.ID, tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
			t.Fatalf("missing Main attention wake: %v", err)
		}

		longDiag := strings.Repeat("d", 1200)
		if _, err := r.service.settleInput(ctx, wakeID, engine.Outcome{Status: "done", Answer: longDiag}); err != nil {
			t.Fatal(err)
		}

		var count int
		var body string
		if err := r.conn.QueryRowContext(ctx, `SELECT count(*), coalesce(max(body), '') FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'owner-sub'`).Scan(&count, &body); err != nil || count != 1 {
			t.Fatalf("want 1 fallback notice, got count=%d, err=%v", count, err)
		}
		if !strings.Contains(body, "Main triage: ") {
			t.Fatalf("fallback notice missing Main triage: %q", body)
		}
		_, diagPart, _ := strings.Cut(body, "Main triage: ")
		if utf8.RuneCountInString(diagPart) != 1000 {
			t.Fatalf("want diagnosis truncated to 1000 runes, got %d", utf8.RuneCountInString(diagPart))
		}
	})

	t.Run("settled after Main resume sends zero notices", func(t *testing.T) {
		t.Parallel()
		r := startNative(t, "echo")
		ctx := t.Context()
		tasks := tasksvc.New(r.conn, r.service.WakeSession)
		r.service.ConfigureTasks(tasks)

		mainConv, err := r.service.Main(ctx, "bot")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: "owner-sub", SessionID: mainConv.ID, Content: "Do work", Attachments: "null",
			Origin: "web", Source: db.SourceUser, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		row, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "bot", Title: "Auto resumed", Status: tasksvc.StatusInProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(ctx, `INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
			VALUES ('bot/new', 'bot', ?, 'owner-sub', 'new', json_object('id', ?))`, mainConv.ID, row.ID); err != nil {
			t.Fatal(err)
		}
		if err := tasks.ReconcileDue(ctx, time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		var wakeID string
		if err := r.conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainConv.ID, tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
			t.Fatalf("missing Main attention wake: %v", err)
		}

		// Main resumes the Task during the wake turn before settling.
		tx, err := r.conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		qtx := r.q.WithTx(tx)
		sub, err := qtx.GetSubmission(ctx, wakeID)
		if err != nil {
			t.Fatal(err)
		}
		mainRow, err := qtx.GetSession(ctx, mainConv.ID)
		if err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		actor, err := tasksvc.BotForInput(ctx, qtx, mainRow, sub, false)
		if err != nil {
			t.Fatal(err)
		}
		cur, err := qtx.GetTask(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tasksvc.NewLedger(qtx).ResumeFromAttention(ctx, actor, db.SourceWake, cur, "Resumed", time.Now().UnixMilli()); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		if _, err := r.service.settleInput(ctx, wakeID, engine.Outcome{Status: "done", Answer: "Resumed it."}); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'owner-sub'`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("want 0 notices after Main resume, got %d, %v", count, err)
		}
	})

	t.Run("failed wake still sends fallback notice", func(t *testing.T) {
		t.Parallel()
		r := startNative(t, "echo")
		ctx := t.Context()
		tasks := tasksvc.New(r.conn, r.service.WakeSession)
		r.service.ConfigureTasks(tasks)

		mainConv, err := r.service.Main(ctx, "bot")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: "owner-sub", SessionID: mainConv.ID, Content: "Do work", Attachments: "null",
			Origin: "web", Source: db.SourceUser, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		row, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "bot", Title: "Failed wake", Status: tasksvc.StatusInProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(ctx, `INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
			VALUES ('bot/new', 'bot', ?, 'owner-sub', 'new', json_object('id', ?))`, mainConv.ID, row.ID); err != nil {
			t.Fatal(err)
		}
		if err := tasks.ReconcileDue(ctx, time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		var wakeID string
		if err := r.conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainConv.ID, tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
			t.Fatalf("missing Main attention wake: %v", err)
		}

		if _, err := r.service.settleInput(ctx, wakeID, engine.Outcome{Status: "unanswered", Reason: "model_error"}); err != nil {
			t.Fatal(err)
		}
		var count int
		var body string
		if err := r.conn.QueryRowContext(ctx, `SELECT count(*), coalesce(max(body), '') FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'owner-sub'`).Scan(&count, &body); err != nil || count != 1 {
			t.Fatalf("want 1 fallback notice on wake failure, got count=%d, err=%v", count, err)
		}
		if strings.Contains(body, "Main triage:") {
			t.Fatalf("failed wake should not attach Main triage: %q", body)
		}
	})

	t.Run("stopping Main triggers fallback notice for pending attention wake", func(t *testing.T) {
		t.Parallel()
		r := startNative(t, "echo")
		ctx := t.Context()
		tasks := tasksvc.New(r.conn, r.service.WakeSession)
		r.service.ConfigureTasks(tasks)

		mainConv, err := r.service.Main(ctx, "bot")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: "owner-sub", SessionID: mainConv.ID, Content: "Do work", Attachments: "null",
			Origin: "web", Source: db.SourceUser, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		row, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
			AssigneeBotID: "bot", Title: "Stopped Main wake", Status: tasksvc.StatusInProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.conn.ExecContext(ctx, `INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
			VALUES ('bot/new', 'bot', ?, 'owner-sub', 'new', json_object('id', ?))`, mainConv.ID, row.ID); err != nil {
			t.Fatal(err)
		}
		if err := tasks.ReconcileDue(ctx, time.UnixMilli(row.NextCheckAt.Int64).Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		var wakeID string
		if err := r.conn.QueryRowContext(ctx, `SELECT id FROM submissions WHERE session_id = ? AND source = 'wake' AND status = 'pending' AND id LIKE ?`,
			mainConv.ID, tasksvc.AttentionWakePrefix(row.ID, row.Generation)+"%").Scan(&wakeID); err != nil {
			t.Fatalf("missing pending Main attention wake: %v", err)
		}

		if err := r.service.cancelSession(ctx, "bot", mainConv.ID, nil); err != nil {
			t.Fatal(err)
		}

		var status string
		if err := r.conn.QueryRowContext(ctx, `SELECT status FROM submissions WHERE id = ?`, wakeID).Scan(&status); err != nil || status != "unanswered" {
			t.Fatalf("expected stopped attention wake to be unanswered, got %q, %v", status, err)
		}
		var count int
		if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = 'owner-sub'`).Scan(&count); err != nil || count != 1 {
			t.Fatalf("want 1 fallback notice after stopping Main, got %d, %v", count, err)
		}
	})
}
