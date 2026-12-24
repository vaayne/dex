package task_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"sync"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/event"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserCollectsConcurrentEventDeliveriesWithoutStartingTasks(t *testing.T) {
	conn, _, svc := openBoardTest(t)
	events := event.New(conn, svc)
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() { collectEventDelivery(t, events, fmt.Sprint(i)) })
	}
	wg.Wait()
	var count int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM tasks `).Scan(&count); err != nil || count != 0 {
		t.Fatalf("want no Tasks after intake: %d, %v", count, err)
	}
	assertWakeCount(t, conn, 0)
}

func TestUserTaskWakeTracksTheLatestTimelineEntry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, q, svc := openBoardTest(t)
	task := createBoardTestTask(t, svc, "Start a delivery", tasksvc.StatusInProgress)
	readWake := func(wantID int64) string {
		t.Helper()
		wake, err := q.GetUnadmittedTaskWake(ctx, task.ResponsibleSessionID.Int64)
		if err != nil {
			t.Fatal(err)
		}
		var payload tasksvc.WakePayload
		if err := json.Unmarshal([]byte(wake.Content), &payload); err != nil || payload.HighWaterEntryID != wantID {
			t.Fatalf("wake Timeline entry = %d, %v; want %d", payload.HighWaterEntryID, err, wantID)
		}
		return wake.ID
	}
	initial := readWake(taskEntry(t, q, task.ID, task.NextEntrySeq-1).ID)
	entry, err := svc.PostEntry(ctx, tasksvc.Owner, db.SourceUser, task.ID, tasksvc.PostEntryParams{
		Kind: "decision", Content: "Use the existing API",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated := readWake(entry.ID); updated != initial {
		t.Fatalf("Timeline update replaced the pending wake: %s to %s", initial, updated)
	}
}

func collectEventDelivery(t *testing.T, events *event.Service, key string) {
	t.Helper()
	r, err := events.Accept(t.Context(), event.Event{
		SubscriptionID: "source", BotID: "assignee", ReceiptKey: key, ChangeKey: key, Type: "opened", Objects: []event.Object{{Type: "issue", Key: key}},
		Summary: "Untrusted entry body", URL: "https://example.invalid/source", OccurredAt: 1,
		Title: "Source task title",
	})
	if err != nil || r.EventID == "" {
		t.Errorf("source event %s: %+v, %v", key, r, err)
	}
}

func assertWakeCount(t *testing.T, conn *sql.DB, want int) {
	t.Helper()
	var got int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE source = 'task'`).Scan(&got); err != nil || got != want {
		t.Fatalf("wake count = %d, %v; want %d", got, err, want)
	}
}
