package event_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserSeesOneSourceChangeAndItsWaitAfterRestart(t *testing.T) {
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
	addTestWait(ctx, t, conn, "default", task.ID, tasksvc.Wait{Namespace: namespace, Type: "review", Object: object, Revision: "v2", AfterAt: 100, Alert: true})

	old := event.Event{Namespace: namespace, ReceiptKey: "push-old", ChangeKey: "review-1", Type: "review", Objects: []event.Object{event.Object(object)}, Revision: "v2", Content: "Old review", OccurredAt: 100, ResolveWait: true}
	if result, err := s.Accept(ctx, old); err != nil || result.ResolvedWaits != 0 || result.TaskID != task.ID {
		t.Fatalf("old event: %+v, %v", result, err)
	}
	conflict := event.Event{Namespace: namespace, ReceiptKey: "push-conflict", Type: "review", Objects: []event.Object{event.Object(object), event.Object(unrelated)}, Revision: "v2", Content: "Ambiguous review", OccurredAt: 102}
	if result, err := s.Accept(ctx, conflict); err != nil || result.Disposition != "conflict" || result.ResolvedWaits != 0 {
		t.Fatalf("conflicting event: %+v, %v", result, err)
	}
	match := old
	match.ReceiptKey, match.ChangeKey, match.OccurredAt, match.Content = "push-new", "review-2", 103, "New review"
	accepted, err := s.Accept(ctx, match)
	if err != nil || accepted.ResolvedWaits != 1 || accepted.Duplicate || !accepted.Alerted || len(*woken) != 1 {
		t.Fatalf("matching event: %+v, %v, woken %v", accepted, err, *woken)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	s, tasks, conn, woken = openEventStore(t, path)
	for _, key := range []string{"push-new", "pull-new", "pull-new"} {
		match.ReceiptKey = key
		replay, err := s.Accept(ctx, match)
		if err != nil || replay.EventID != accepted.EventID || !replay.Duplicate || replay.ResolvedWaits != 0 || replay.Alerted {
			t.Fatalf("replay %s: %+v, %v", key, replay, err)
		}
	}
	if len(*woken) != 0 {
		t.Fatalf("a replay woke delivery: %v", *woken)
	}
	var alertID, content string
	err = conn.QueryRowContext(ctx, `SELECT id, content FROM submissions WHERE source = 'task' AND status = 'pending'`).Scan(&alertID, &content)
	if err != nil || strings.Contains(content, "New review") || !strings.Contains(content, `"reason":"gate_unblocked"`) {
		t.Fatalf("the responsible Session must have a pointer-only decision: %q, %v", content, err)
	}
	if linked, err := sqlc.New(conn).TaskForInput(ctx, alertID); err != nil || linked != task.ID {
		t.Fatalf("the wake must belong to the Task: %q, %v", linked, err)
	}
	var alerts int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM submissions").Scan(&alerts); err != nil || alerts != 1 {
		t.Fatalf("expected exactly one wake, got %d, %v", alerts, err)
	}
	detail, err := tasks.Detail(ctx, task.ID)
	if err != nil || len(detail.Entries) != 3 || detail.Entries[2].Content != "New review" {
		t.Fatalf("timeline: %+v, %v", detail, err)
	}
	waits := detail.Waits
	if len(waits) != 1 || waits[0].ResolvedBy.String != accepted.EventID {
		t.Fatalf("waits after restart: %+v", waits)
	}
}

func TestUserGetsNoAlertWithoutAnAlertRule(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tasks, conn, woken := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	if _, err := sqlc.New(conn).CreateBot(ctx, sqlc.CreateBotParams{ID: "default", Name: "Dex", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	const namespace = "test/account"
	quiet, loud, closed := tasksvc.Object{Type: "proposal", Key: "quiet"}, tasksvc.Object{Type: "proposal", Key: "loud"}, tasksvc.Object{Type: "proposal", Key: "closed"}
	waits := map[tasksvc.Object]bool{quiet: false, loud: true, closed: true}
	taskIDs := map[tasksvc.Object]string{}
	for object, alert := range waits {
		task, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "default", Title: object.Key, Status: tasksvc.StatusInProgress})
		if err != nil {
			t.Fatal(err)
		}
		taskIDs[object] = task.ID
		linkTestObject(ctx, t, conn, "default", task.ID, namespace, object)
		addTestWait(ctx, t, conn, "default", task.ID, tasksvc.Wait{Namespace: namespace, Type: "review", Object: object, AfterAt: 1, Alert: alert})
	}
	if _, err := tasks.UpdateTask(ctx, taskIDs[closed], tasksvc.UpdateParams{Status: new(tasksvc.StatusCancelled)}); err != nil {
		t.Fatal(err)
	}
	*woken = nil // Ignore initial delivery and cancellation signals.
	review := func(key string, object tasksvc.Object, recordOnly bool) event.Receipt {
		t.Helper()
		got, err := s.Accept(ctx, event.Event{Namespace: namespace, ReceiptKey: key, ChangeKey: key, Type: "review", Objects: []event.Object{event.Object(object)}, Content: "Approve", OccurredAt: 10, ResolveWait: !recordOnly})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// A wait without an alert resolves silently.
	if got := review("quiet", quiet, false); got.ResolvedWaits != 1 || got.Alerted {
		t.Fatalf("a wait without an alert woke the delivery Session: %+v", got)
	}
	// A record-only event and an event on a closed Task resolve nothing and alert nobody.
	if got := review("outsider", loud, true); got.ResolvedWaits != 0 || got.Alerted {
		t.Fatalf("a record-only event woke the delivery Session: %+v", got)
	}
	if got := review("late", closed, false); got.ResolvedWaits != 0 || got.Alerted {
		t.Fatalf("an event on a closed Task woke the delivery Session: %+v", got)
	}
	// An unmatched event has no Task and so no alert.
	if got := review("stray", tasksvc.Object{Type: "proposal", Key: "unknown"}, false); got.Disposition != "unmatched" || got.Alerted {
		t.Fatalf("an unmatched event woke the delivery Session: %+v", got)
	}
	if len(*woken) != 0 {
		t.Fatalf("Main was woken: %v", *woken)
	}
	var alerts int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM submissions WHERE instr(content, 'gate_unblocked') > 0").Scan(&alerts); err != nil || alerts != 0 {
		t.Fatalf("expected no alerts, got %d, %v", alerts, err)
	}
	// The alert wait still alerts once a trusted review arrives.
	if got := review("member", loud, false); got.ResolvedWaits != 1 || !got.Alerted || len(*woken) != 1 {
		t.Fatalf("the alert wait did not wake the delivery Session: %+v, %v", got, *woken)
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

func addTestWait(ctx context.Context, t *testing.T, conn *sql.DB, botID, taskID string, wait tasksvc.Wait) {
	t.Helper()
	var alert int64
	if wait.Alert {
		alert = 1
	}
	if n, err := sqlc.New(conn).AddTaskWait(ctx, sqlc.AddTaskWaitParams{
		BotID: botID, TaskID: taskID, Namespace: wait.Namespace, EventType: wait.Type,
		ObjectType: wait.Object.Type, ObjectKey: wait.Object.Key, Revision: wait.Revision,
		AfterAt: wait.AfterAt, Alert: alert, DeadlineAt: sql.NullInt64{Int64: wait.Deadline, Valid: wait.Deadline > 0},
	}); err != nil || n != 1 {
		t.Fatalf("add test wait: %d, %v", n, err)
	}
}
