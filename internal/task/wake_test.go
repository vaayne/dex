package task_test

import (
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/recally-io/dex/internal/event"
)

func TestUserGetsFiveReadyTasksWithoutStartingMainOnConcurrentSourceEvents(t *testing.T) {
	conn, _, svc := openBoardTest(t)
	events := event.New(conn, svc)
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() { createSourceTask(t, events, fmt.Sprint(i)) })
	}
	wg.Wait()
	var count int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM tasks WHERE status = 'ready' AND responsible_session_id IS NULL`).Scan(&count); err != nil || count != 5 {
		t.Fatalf("want five Ready and untouched Tasks: %d, %v", count, err)
	}
	assertWakeCount(t, conn, 0)
}

func createSourceTask(t *testing.T, events *event.Service, key string) string {
	t.Helper()
	r, err := events.Accept(t.Context(), event.Event{
		Namespace: "source", ReceiptKey: key, Type: "opened", Objects: []event.Object{{Type: "issue", Key: key}},
		Content: "Untrusted entry body", SourceURL: "https://example.invalid/source", OccurredAt: 1,
		TaskBotID: "assignee", Title: "Source task title", CreateTask: true,
	})
	if err != nil || r.Alerted || r.TaskID == "" {
		t.Errorf("source event %s: %+v, %v", key, r, err)
	}
	return r.TaskID
}

func assertWakeCount(t *testing.T, conn *sql.DB, want int) {
	t.Helper()
	var got int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE source = 'task'`).Scan(&got); err != nil || got != want {
		t.Fatalf("wake count = %d, %v; want %d", got, err, want)
	}
}
