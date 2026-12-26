package event_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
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
	got, err := s.AcceptBatch(ctx, []event.Event{first, invalid}, func(ctx context.Context, tx sqlc.DBTX) error {
		called = true
		return sqlc.New(tx).SetUpdateChannel(ctx, "prerelease")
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
	got, err := s.AcceptBatch(ctx, []event.Event{original, redelivered}, func(ctx context.Context, tx sqlc.DBTX) error {
		calls++
		return sqlc.New(tx).SetUpdateChannel(ctx, "prerelease")
	})
	if err != nil || len(got) != 2 || calls != 1 {
		t.Fatalf("duplicate batch: receipts = %+v, callbacks = %d, err = %v", got, calls, err)
	}
	for _, receipt := range got {
		if !receipt.Duplicate || receipt.EventID != saved.EventID {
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

func TestUserBatchCommitsEventsAndCallerCursorTogether(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	batch := []event.Event{batchEvent("first"), batchEvent("second")}
	save := func(ctx context.Context, tx sqlc.DBTX) error {
		txq := sqlc.New(tx)
		assertRowCount(ctx, t, conn, "events", 0)
		for _, e := range batch {
			row, err := txq.GetEventByReceipt(ctx, sqlc.GetEventByReceiptParams{Namespace: "source:" + e.SubscriptionID, ReceiptKey: e.ReceiptKey})
			if err != nil || row.ID == "" {
				t.Fatalf("caller transaction cannot see event %s: %+v, %v", e.ReceiptKey, row, err)
			}
		}
		return txq.SetUpdateChannel(ctx, "prerelease")
	}

	failure := errors.New("caller state rejected")
	if got, err := s.AcceptBatch(ctx, batch, func(ctx context.Context, tx sqlc.DBTX) error {
		if err := save(ctx, tx); err != nil {
			return err
		}
		return failure
	}); !errors.Is(err, failure) || got != nil {
		t.Fatalf("failed batch returned receipts or lost callback error: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "events", 0)
	assertRowCount(ctx, t, conn, "event_receipts", 0)
	assertUpdateChannel(ctx, t, sqlc.New(conn), "stable")

	if got, err := s.AcceptBatch(ctx, batch, save); err != nil || len(got) != 2 || got[0].Duplicate || got[1].Duplicate {
		t.Fatalf("batch receipts: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "events", 2)
	assertRowCount(ctx, t, conn, "tasks", 0)
	assertUpdateChannel(ctx, t, sqlc.New(conn), "prerelease")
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
	return event.Event{SubscriptionID: "batch-test", BotID: "bot", ReceiptKey: key, ChangeKey: key, Type: "review", OccurredAt: 2, Summary: key,
		Objects: []event.Object{{Type: "issue", Key: key}}}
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

func TestUserSourceIntakeEnforcesStructuredFieldLimits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))

	// Given an event at the title, summary and URL limits.
	entry := batchEvent("valid")
	entry.Title = strings.Repeat("审", 200)
	entry.Summary = strings.Repeat("阅", 2000)
	const prefix = "https://example.test/"
	entry.URL = prefix + strings.Repeat("x", 2048-len(prefix))

	// When an adapter gives a field over its limit or a URL that cannot be displayed safely.
	for _, tc := range []struct {
		name string
		edit func(*event.Event)
	}{
		{"title-limit", func(e *event.Event) { e.Title += "审" }},
		{"summary-limit", func(e *event.Event) { e.Summary += "阅" }},
		{"url-limit", func(e *event.Event) { e.URL += "x" }},
		{"url-scheme", func(e *event.Event) { e.URL = "http://example.test/" }},
		{"url-host", func(e *event.Event) { e.URL = "https:///path" }},
		{"url-credentials", func(e *event.Event) { e.URL = "https://user:pass@example.test/" }},
	} {
		invalid := entry
		invalid.ReceiptKey, invalid.ChangeKey = tc.name, tc.name
		tc.edit(&invalid)
		if got, err := s.Accept(ctx, invalid); !errors.Is(err, event.ErrInvalid) || got.EventID != "" {
			t.Fatalf("%s: %+v, %v; want invalid event", tc.name, got, err)
		}
	}

	// Then intake accepts the bounded event and stores only that row.
	if got, err := s.Accept(ctx, entry); err != nil || got.EventID == "" {
		t.Fatalf("bounded event: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "events", 1)
	assertRowCount(ctx, t, conn, "event_receipts", 1)
}
