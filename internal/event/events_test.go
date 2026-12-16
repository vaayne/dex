package event_test

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserSeesOneSourceChangeAndMatchesEventMonitorAfterRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	s, tasks, conn, woken := openEventStore(t, path)
	if _, err := sqlc.New(conn).CreateBot(ctx, sqlc.CreateBotParams{ID: "default", Name: "Dex", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "default", Title: "Review the change", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	other, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "default", Title: "Other work"})
	if err != nil {
		t.Fatal(err)
	}
	object := tasksvc.Object{Type: "proposal", Key: "1"}
	unrelated := tasksvc.Object{Type: "proposal", Key: "2"}
	const namespace = "test/account"
	*woken = nil // Ignore the initial delivery decision.
	linkTestObject(ctx, t, conn, "default", task.ID, namespace, object)
	linkTestObject(ctx, t, conn, "default", other.ID, namespace, unrelated)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	monID := addTestEventMonitor(ctx, t, conn, "default", task.ResponsibleSessionID.Int64, namespace, object, "review", "v2", deadline)

	wrongRev := event.Event{Namespace: namespace, ReceiptKey: "push-old", ChangeKey: "review-1", Type: "review", Objects: []event.Object{event.Object(object)}, Revision: "v1", Content: "Old review", OccurredAt: 100, ResolveWait: true}
	if result, err := s.Accept(ctx, wrongRev); err != nil || result.TaskID != task.ID || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("wrong revision event: %+v, %v", result, err)
	}
	conflict := event.Event{Namespace: namespace, ReceiptKey: "push-conflict", Type: "review", Objects: []event.Object{event.Object(object), event.Object(unrelated)}, Revision: "v2", Content: "Ambiguous review", OccurredAt: 102, ResolveWait: true}
	if result, err := s.Accept(ctx, conflict); err != nil || result.Disposition != "conflict" || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("conflicting event: %+v, %v", result, err)
	}
	match := wrongRev
	match.ReceiptKey, match.ChangeKey, match.Revision, match.OccurredAt, match.Content = "push-new", "review-2", "v2", 103, "New review"
	accepted, err := s.Accept(ctx, match)
	if err != nil || accepted.TaskID != task.ID || accepted.Duplicate || accepted.Alerted {
		t.Fatalf("matching event: %+v, %v", accepted, err)
	}
	if due := monitorDueAt(ctx, t, conn, monID); due >= deadline {
		t.Fatalf("matching trusted event did not move event monitor due_at forward: due=%d deadline=%d", due, deadline)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	s, tasks, _, woken = openEventStore(t, path)
	for _, key := range []string{"push-new", "pull-new", "pull-new"} {
		match.ReceiptKey = key
		replay, err := s.Accept(ctx, match)
		if err != nil || replay.EventID != accepted.EventID || !replay.Duplicate || replay.Alerted {
			t.Fatalf("replay %s: %+v, %v", key, replay, err)
		}
	}
	if len(*woken) != 0 {
		t.Fatalf("a replay woke delivery: %v", *woken)
	}
	detail, err := tasks.Detail(ctx, task.ID)
	if err != nil || len(detail.Entries) != 3 || detail.Entries[2].Content != "New review" {
		t.Fatalf("timeline: %+v, %v", detail, err)
	}
}

func TestUserTrustsOnlyAuthorizedEventsForEventMonitors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tasks, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	if _, err := sqlc.New(conn).CreateBot(ctx, sqlc.CreateBotParams{ID: "default", Name: "Dex", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	const namespace = "test/account"
	obj := tasksvc.Object{Type: "proposal", Key: "loud"}
	tsk, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "default", Title: obj.Key, Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	linkTestObject(ctx, t, conn, "default", tsk.ID, namespace, obj)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	monID := addTestEventMonitor(ctx, t, conn, "default", tsk.ResponsibleSessionID.Int64, namespace, obj, "review", "v1", deadline)

	review := func(key string, object tasksvc.Object, resolveWait bool, botID string) event.Receipt {
		t.Helper()
		got, err := s.Accept(ctx, event.Event{Namespace: namespace, ReceiptKey: key, ChangeKey: key, Type: "review", Objects: []event.Object{event.Object(object)}, Revision: "v1", Content: "Approve", OccurredAt: 10, ResolveWait: resolveWait, TaskBotID: botID})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// A record-only event does not trust the event or match the Monitor.
	if got := review("outsider", obj, false, ""); got.TaskID != tsk.ID || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("a record-only event matched the monitor: %+v", got)
	}
	// An unmatched event with no bot ID does not write trusted_bot_id or match any Monitor.
	if got := review("stray", tasksvc.Object{Type: "proposal", Key: "unknown"}, true, ""); got.Disposition != "unmatched" || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("an unmatched shared event matched the monitor: %+v", got)
	}
	var trusted sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT trusted_bot_id FROM events WHERE change_key = 'stray'`).Scan(&trusted); err != nil || trusted.Valid {
		t.Fatalf("unmatched shared event must leave trusted_bot_id NULL, got %+v, %v", trusted, err)
	}
	// A trusted event on the linked object uses target.AssigneeBotID even when TaskBotID is empty.
	if got := review("member", obj, true, ""); got.TaskID != tsk.ID || monitorDueAt(ctx, t, conn, monID) >= deadline {
		t.Fatalf("trusted event on linked object did not match monitor: %+v", got)
	}
}

func openEventStore(t *testing.T, path string) (*event.Service, *tasksvc.Service, *sql.DB, *[]int64) {
	t.Helper()
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	woken := new([]int64)
	tasks := tasksvc.New(conn, func(id int64) { *woken = append(*woken, id) })
	return event.New(conn, tasks), tasks, conn, woken
}

func linkTestObject(ctx context.Context, t *testing.T, conn *sql.DB, botID, taskID, namespace string, object tasksvc.Object) {
	t.Helper()
	if n, err := sqlc.New(conn).LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{
		BotID: botID, TaskID: taskID, Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key,
	}); err != nil || n != 1 {
		t.Fatalf("link test object: %d, %v", n, err)
	}
}

func addTestEventMonitor(ctx context.Context, t *testing.T, conn *sql.DB, botID string, sessionID int64, namespace string, object tasksvc.Object, eventType, revision string, deadline int64) string {
	t.Helper()
	filter, err := json.Marshal(struct {
		Namespace  string `json:"namespace"`
		ObjectType string `json:"objectType"`
		ObjectKey  string `json:"objectKey"`
		EventType  string `json:"eventType"`
		Revision   string `json:"revision"`
		DeadlineAt int64  `json:"deadlineAt"`
	}{namespace, object.Type, object.Key, eventType, revision, deadline})
	if err != nil {
		t.Fatal(err)
	}
	wake, err := sqlc.New(conn).GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil {
		t.Fatalf("get task wake for event monitor: %v", err)
	}
	id := "mon-" + object.Key + "-" + eventType
	if n, err := sqlc.New(conn).CreateMonitor(ctx, sqlc.CreateMonitorParams{
		ID: id, OperationKey: "op-" + id, BotID: botID, SessionID: sessionID,
		RootRequestID: wake.ID, SourceSubmissionID: wake.ID,
		DueAt: deadline, TimeZone: "UTC", Prompt: eventType, CreatedAt: 1, UpdatedAt: 1,
		CheckEnv: "{}", EventFilter: string(filter), MaxRuns: 1, ExpiresAt: deadline,
	}); err != nil || n != 1 {
		t.Fatalf("create event monitor: %d, %v", n, err)
	}
	return id
}

func monitorDueAt(ctx context.Context, t *testing.T, conn *sql.DB, id string) int64 {
	t.Helper()
	var due int64
	if err := conn.QueryRowContext(ctx, `SELECT due_at FROM monitors WHERE id = ?`, id).Scan(&due); err != nil {
		t.Fatal(err)
	}
	return due
}
