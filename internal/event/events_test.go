package event_test

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	tasksvc "github.com/vaayne/dex/internal/task"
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
	object := tasksvc.Object{Type: "proposal", Key: "1"}
	const namespace = "source:account"
	*woken = nil
	linkTestObject(ctx, t, conn, "default", task.ID, namespace, object)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	monID := addTestEventMonitor(ctx, t, conn, "default", task.ResponsibleSessionID.Int64, namespace, object, "review", "v2", deadline)

	wrongRev := event.Event{SubscriptionID: "account", BotID: "default", ReceiptKey: "push-old", ChangeKey: "review-1",
		Type: "review", Objects: []event.Object{event.Object(object)}, Revision: "v1", Summary: "Old review", OccurredAt: 100, TrustedMonitor: true}
	if result, err := s.Accept(ctx, wrongRev); err != nil || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("wrong revision event: %+v, %v", result, err)
	}
	match := wrongRev
	match.ReceiptKey, match.ChangeKey, match.Revision, match.OccurredAt, match.Summary = "push-new", "review-2", "v2", 103, "New review"
	accepted, err := s.Accept(ctx, match)
	if err != nil || accepted.Duplicate {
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
		if err != nil || replay.EventID != accepted.EventID || !replay.Duplicate {
			t.Fatalf("replay %s: %+v, %v", key, replay, err)
		}
	}
	if len(*woken) != 0 {
		t.Fatalf("a replay woke delivery: %v", *woken)
	}
	detail, err := tasks.Detail(ctx, task.ID)
	if err != nil || len(detail.Entries) != 1 {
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
	const namespace = "source:account"
	obj := tasksvc.Object{Type: "proposal", Key: "loud"}
	tsk, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "default", Title: obj.Key, Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	linkTestObject(ctx, t, conn, "default", tsk.ID, namespace, obj)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	monID := addTestEventMonitor(ctx, t, conn, "default", tsk.ResponsibleSessionID.Int64, namespace, obj, "review.approved", "v1", deadline)

	match := event.Event{SubscriptionID: "account", BotID: "default", Type: "review.approved",
		Objects: []event.Object{event.Object(obj)}, Revision: "v1", OccurredAt: 10, TrustedMonitor: true}
	for _, tc := range []struct {
		key    string
		change func(*event.Event)
	}{
		{"custom-source", func(e *event.Event) { e.TrustedMonitor = false }},
		{"different-bot", func(e *event.Event) { e.BotID = "elsewhere" }},
		{"different-source", func(e *event.Event) { e.SubscriptionID = "another" }},
		{"different-object", func(e *event.Event) { e.Objects = []event.Object{{Type: "proposal", Key: "other"}} }},
		{"review-completed", func(e *event.Event) { e.Type = "review.completed" }},
	} {
		entry := match
		entry.ReceiptKey, entry.ChangeKey = tc.key, tc.key
		tc.change(&entry)
		if got, err := s.Accept(ctx, entry); err != nil || monitorDueAt(ctx, t, conn, monID) != deadline {
			t.Fatalf("%s changed the Monitor: %+v, %v", tc.key, got, err)
		}
	}
	match.ReceiptKey, match.ChangeKey = "verified", "verified"
	saveErr := errors.New("cursor update failed")
	if got, err := s.AcceptBatch(ctx, []event.Event{match}, func(context.Context, *sqlc.Queries) error {
		return saveErr
	}); !errors.Is(err, saveErr) || got != nil || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("rolled-back event changed the Monitor: %+v, %v", got, err)
	}
	if got, err := s.Accept(ctx, match); err != nil || monitorDueAt(ctx, t, conn, monID) >= deadline {
		t.Fatalf("matching verified event did not move the Monitor: %+v, %v", got, err)
	}
}

func TestUserSortsTrustedEventsUntilTheyMatchAMonitor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tasks, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	q := sqlc.New(conn)
	sessionTask, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "bot", Title: "Wait for CI", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	obj := tasksvc.Object{Type: "pull", Key: "1"}
	const source = "ci"
	makeEvent := func(key, kind string) event.Receipt {
		t.Helper()
		got, err := s.Accept(ctx, event.Event{
			SubscriptionID: source, BotID: "bot", ReceiptKey: key, ChangeKey: key, Type: kind, Revision: "rev",
			Objects: []event.Object{event.Object(obj)}, OccurredAt: time.Now().UnixMilli(), TrustedMonitor: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	checkSorting := func(want ...string) {
		t.Helper()
		events, err := q.ListUnsortedEventSubscriptionEvents(ctx, sqlc.ListUnsortedEventSubscriptionEventsParams{
			SubscriptionID: sql.NullString{String: source, Valid: true}, ConsumedSeq: sql.NullInt64{Valid: true},
		})
		if err != nil || len(events) != len(want) {
			t.Fatalf("sorting candidates: %+v, %v; want %v", events, err, want)
		}
		for i, id := range want {
			if events[i].ID != id {
				t.Fatalf("sorting candidates: %+v; want %v", events, want)
			}
		}
	}

	// Given trusted events before a wait exists.
	prior := makeEvent("completed", "check.completed")
	unmatched := makeEvent("unmatched", "review.approved")
	checkSorting(prior.EventID, unmatched.EventID)

	// When registration matches a prior event and intake matches a different Monitor.
	deadline := time.Now().Add(time.Hour).UnixMilli()
	sid := sessionTask.ResponsibleSessionID.Int64
	priorMonitor := addTestEventMonitor(ctx, t, conn, "bot", sid, "source:"+source, obj, "check.completed", "rev", deadline)
	if err := q.MatchSourceMonitors(ctx, sqlc.MatchSourceMonitorsParams{BotID: "bot", Now: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	newMonitor := addTestEventMonitor(ctx, t, conn, "bot", sid, "source:"+source, obj, "check.success", "rev", deadline)
	makeEvent("success", "check.success")

	// Then both Monitors can fire and the trusted event without a match is still sorted.
	if monitorDueAt(ctx, t, conn, priorMonitor) >= deadline || monitorDueAt(ctx, t, conn, newMonitor) >= deadline {
		t.Fatal("the trusted inputs did not match both Monitors")
	}
	checkSorting(unmatched.EventID)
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

func TestUserResumesExternalWaitOnTrustedEvent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tasks, conn, wakes := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	row, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "CI", Status: tasksvc.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	*wakes = nil
	wait := tasksvc.ExternalWait{Target: "CI", Reason: "Build", Namespace: new("source:ci"), EventType: new("success"), Revision: new("rev"), ObjectType: new("pull"), ObjectKey: new("42")}
	card, err := tasks.UpdateTask(ctx, row.ID, tasksvc.UpdateParams{ExternalWait: &wait})
	if err != nil || card.Task.NextCheckAt.Valid {
		t.Fatalf("event wait: %+v %v", card, err)
	}
	for _, key := range []string{"untrusted", "trusted", "trusted"} {
		e := event.Event{SubscriptionID: "ci", BotID: "bot", ReceiptKey: key, ChangeKey: key, Type: "success", Revision: "rev", Objects: []event.Object{{Type: "pull", Key: "42"}}, OccurredAt: time.Now().UnixMilli(), TrustedMonitor: key == "trusted"}
		if _, err := s.Accept(ctx, e); err != nil {
			t.Fatal(err)
		}
		if err := tasks.ReconcileDue(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		if key == "untrusted" && len(*wakes) > 0 {
			t.Fatal("untrusted event resumed delivery")
		}
	}
	if len(*wakes) != 1 || (*wakes)[0] != row.ResponsibleSessionID.Int64 {
		t.Fatalf("unexpected wakes %v", *wakes)
	}
}
