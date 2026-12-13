package task_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"sync"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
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

func pendingWake(t *testing.T, q *sqlc.Queries, main int64) sqlc.Submission {
	t.Helper()
	wake, err := q.GetUnadmittedTaskWake(t.Context(), main)
	if err != nil {
		t.Fatalf("pending wake for Session %d: %v", main, err)
	}
	return wake
}

func readWake(t *testing.T, wake sqlc.Submission) tasksvc.WakePayload {
	t.Helper()
	var payload tasksvc.WakePayload
	if err := json.Unmarshal([]byte(wake.Content), &payload, json.RejectUnknownMembers(true)); err != nil || payload.HighWaterEntryID <= 0 {
		t.Fatalf("expected a pointer-only wake, got %q, %v", wake.Content, err)
	}
	return payload
}

func assertWakeCount(t *testing.T, conn *sql.DB, want int) {
	t.Helper()
	var got int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE kind = 'task_wake'`).Scan(&got); err != nil || got != want {
		t.Fatalf("wake count = %d, %v; want %d", got, err, want)
	}
}
