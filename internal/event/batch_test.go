package event_test

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	"github.com/recally-io/dex/internal/task"
)

func TestUserBatchRejectsInvalidSecondEventBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, woken := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	first, invalid := batchEvent("first"), batchEvent("second")
	invalid.OccurredAt = 0
	// A trigger makes a first write fail, so the invalid index must come from preflight.
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER reject_receipt BEFORE INSERT ON event_receipts
		BEGIN SELECT RAISE(ABORT, 'validation must precede writes'); END`); err != nil {
		t.Fatal(err)
	}
	called := false
	got, err := s.AcceptBatch(ctx, []event.Event{first, invalid}, func(ctx context.Context, q *sqlc.Queries) error {
		called = true
		return q.SetUpdateChannel(ctx, "prerelease")
	})
	if !errors.Is(err, event.ErrInvalid) || !strings.Contains(err.Error(), "event[1]") || called || got != nil {
		t.Fatalf("invalid batch: receipts = %+v, callback = %t, err = %v", got, called, err)
	}
	assertRowCount(ctx, t, conn, "events", 0)
	assertRowCount(ctx, t, conn, "event_receipts", 0)
	assertUpdateChannel(ctx, t, sqlc.New(conn), "stable")
	if len(*woken) != 0 {
		t.Fatalf("invalid batch woke a Session: %v", *woken)
	}
}

func TestUserBatchSavesCallerStateForDuplicateDeliveries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, woken := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	original := batchEvent("original")
	saved, err := s.Accept(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	redelivered := original
	redelivered.ReceiptKey = "another delivery of the same change"
	calls := 0
	got, err := s.AcceptBatch(ctx, []event.Event{original, redelivered}, func(ctx context.Context, q *sqlc.Queries) error {
		calls++
		return q.SetUpdateChannel(ctx, "prerelease")
	})
	if err != nil || len(got) != 2 || calls != 1 {
		t.Fatalf("duplicate batch: receipts = %+v, callbacks = %d, err = %v", got, calls, err)
	}
	for _, receipt := range got {
		if !receipt.Duplicate || receipt.EventID != saved.EventID || receipt.Alerted || receipt.Held {
			t.Fatalf("unexpected duplicate receipt: %+v", receipt)
		}
	}
	assertRowCount(ctx, t, conn, "events", 1)
	assertRowCount(ctx, t, conn, "event_receipts", 2)
	assertUpdateChannel(ctx, t, sqlc.New(conn), "prerelease")
	if len(*woken) != 0 {
		t.Fatalf("a duplicate woke a Session: %v", *woken)
	}
}

func TestUserBatchCommitsBeforeDeliveringOnlyTheExistingTaskDecision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tasks, conn, woken := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	target, err := tasks.CreateTask(ctx, task.Owner, db.SourceUser, task.CreateTaskParams{AssigneeBotID: "bot", Title: "Existing Task", Status: task.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	*woken = nil
	attach, create := batchEvent("attach"), batchEvent("create")
	link := task.Object(attach.Objects[0])
	linkTestObject(ctx, t, conn, "bot", target.ID, attach.Namespace, link)
	addTestWait(ctx, t, conn, "bot", target.ID, task.Wait{
		Namespace: attach.Namespace, Object: link, Type: attach.Type, AfterAt: 1, Alert: true,
	})
	create.TaskBotID, create.Title = "bot", "New Task"
	q := sqlc.New(conn)
	var notified []int64
	tasks.SetOnEntry(func(id int64) {
		assertRowCount(ctx, t, conn, "events", 2)
		assertUpdateChannel(ctx, t, q, "prerelease")
		notified = append(notified, id)
	})
	save := func(ctx context.Context, txq *sqlc.Queries) error {
		assertRowCount(ctx, t, conn, "events", 0)
		if len(*woken) != 0 || len(notified) != 0 {
			t.Fatalf("notification before commit: Main %v, Timeline %v", *woken, notified)
		}
		for _, e := range []event.Event{attach, create} {
			row, err := txq.GetEventByReceipt(ctx, sqlc.GetEventByReceiptParams{Namespace: e.Namespace, ReceiptKey: e.ReceiptKey})
			if err != nil || !row.TaskID.Valid {
				t.Fatalf("caller transaction cannot see routed event %s: %+v, %v", e.ReceiptKey, row, err)
			}
		}
		return txq.SetUpdateChannel(ctx, "prerelease")
	}
	batch := []event.Event{attach, create}
	failure := errors.New("caller state rejected")
	if got, err := s.AcceptBatch(ctx, batch, func(ctx context.Context, q *sqlc.Queries) error {
		if err := save(ctx, q); err != nil {
			return err
		}
		return failure
	}); !errors.Is(err, failure) || got != nil {
		t.Fatalf("failed batch returned receipts or lost callback error: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "events", 0)
	assertRowCount(ctx, t, conn, "event_receipts", 0)
	assertRowCount(ctx, t, conn, "tasks", 1)
	assertUpdateChannel(ctx, t, sqlc.New(conn), "stable")
	assertRowCount(ctx, t, conn, "submissions", 1)

	got, err := s.AcceptBatch(ctx, batch, save)
	if err != nil || len(got) != 2 || got[0].TaskID != target.ID || got[0].ResolvedWaits != 1 || !got[0].Alerted ||
		got[1].TaskID == "" || got[1].TaskID == target.ID || got[1].Alerted || got[1].Duplicate {
		t.Fatalf("batch routing: %+v, %v", got, err)
	}
	newTask, err := q.GetTask(ctx, got[1].TaskID)
	if err != nil || newTask.Title != create.Title || newTask.Status != task.StatusReady || newTask.ResponsibleSessionID.Valid || len(*woken) != 1 || (*woken)[0] != target.ResponsibleSessionID.Int64 || len(notified) != 2 {
		t.Fatalf("committed Task = %+v, delivery notifications = %v, Timeline notifications = %v, err = %v", newTask, *woken, notified, err)
	}
	wake, err := q.GetUnadmittedTaskWake(ctx, (*woken)[0])
	if err != nil {
		t.Fatal(err)
	}
	var payload task.WakePayload
	want := []task.WakeItem{{TaskKey: task.FormatKey(target.Number), Reason: task.WakeAssigned}, {TaskKey: task.FormatKey(target.Number), Reason: task.WakeGateUnblocked, CauseID: "source:" + got[0].EventID}}
	if err := json.Unmarshal([]byte(wake.Content), &payload); err != nil || !slices.Equal(payload.Items, want) {
		t.Fatalf("delivery decision = %+v, %v; want %+v", payload, err, want)
	}
}

func TestUserBatchDoesNotCreateTaskForSeveralObjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, woken := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	entry := batchEvent("multi")
	entry.Objects = append(entry.Objects, event.Object{Type: "issue", Key: "other"})
	entry.TaskBotID, entry.Title, entry.HoldUnmatched = "bot", "Must not create a Task", true
	got, err := s.AcceptBatch(ctx, []event.Event{entry}, nil)
	if err != nil || len(got) != 1 || got[0].TaskID != "" || got[0].Disposition != "unmatched" || !got[0].Held {
		t.Fatalf("multi-object batch: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "tasks", 0)
	assertRowCount(ctx, t, conn, "event_holds", 1)
	if len(*woken) != 0 {
		t.Fatalf("unmatched event woke a Session: %v", *woken)
	}
}

func TestUserBatchRejectsMoreThanOneHundredEvents(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	entries := make([]event.Event, 101)
	for i := range entries {
		entries[i] = batchEvent("same delivery")
	}
	if got, err := s.AcceptBatch(ctx, entries[:100], nil); err != nil || len(got) != 100 {
		t.Fatalf("100 events: %d receipts, %v", len(got), err)
	}
	if got, err := s.AcceptBatch(ctx, entries, nil); !errors.Is(err, event.ErrInvalid) || got != nil {
		t.Fatalf("101 events: %d receipts, %v", len(got), err)
	}
	assertRowCount(ctx, t, conn, "events", 1)
}

func batchEvent(key string) event.Event {
	return event.Event{Namespace: "batch/test", ReceiptKey: key, ChangeKey: key, Type: "review", OccurredAt: 2, Content: key,
		Objects: []event.Object{{Type: "issue", Key: key}}, CreateTask: true, ResolveWait: true}
}

func seedBatchBot(t *testing.T, conn *sql.DB) {
	t.Helper()
	if _, err := sqlc.New(conn).CreateBot(t.Context(), sqlc.CreateBotParams{ID: "bot", Name: "Bot", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
}

func assertRowCount(ctx context.Context, t *testing.T, conn *sql.DB, table string, want int) {
	t.Helper()
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != want {
		t.Fatalf("%s count = %d, %v; want %d", table, count, err, want)
	}
}

func assertUpdateChannel(ctx context.Context, t *testing.T, q *sqlc.Queries, want string) {
	t.Helper()
	settings, err := q.GetSystemSettings(ctx)
	if err != nil || settings.UpdateChannel != want {
		t.Fatalf("update channel = %q, %v; want %q", settings.UpdateChannel, err, want)
	}
}
