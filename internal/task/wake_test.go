package task_test

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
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

func TestUserKeepsLatestWakeWhenAdmissionOverlapsWithAnAlert(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()

	events := event.New(conn, svc)
	// Given a single Task has a wake, and two later events resolve alert waits while admission is in flight.
	taskID := createSourceTask(t, events, "one")
	started, err := svc.UpdateTask(ctx, taskID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)})
	if err != nil {
		t.Fatal(err)
	}
	chat := started.Task.ResponsibleSessionID.Int64
	first := pendingWake(t, q, chat)
	object := tasksvc.Object{Type: "issue", Key: "one"}
	want := []tasksvc.WakeItem{{TaskKey: "T-1", Reason: tasksvc.WakeAssigned}}
	for i := range 2 {
		after := int64(i + 2)
		wait := tasksvc.Wait{Namespace: "source", Type: "reviewed", Object: object, AfterAt: after, Alert: true}
		if err := svc.AddWait(ctx, "assignee", taskID, wait); err != nil {
			t.Fatal(err)
		}
		r, err := events.Accept(ctx, event.Event{Namespace: "source", ReceiptKey: fmt.Sprint(after), Type: wait.Type, Objects: []event.Object{event.Object(object)}, OccurredAt: after + 1, ResolveWait: true})
		if err != nil || !r.Alerted || r.ResolvedWaits != 1 {
			t.Fatalf("alert wait: %+v, %v", r, err)
		}
		want = append(want, tasksvc.WakeItem{TaskKey: "T-1", Reason: tasksvc.WakeGateUnblocked, CauseID: "source:" + r.EventID})
	}
	latest := pendingWake(t, q, chat)
	if first.ID != latest.ID || !slices.Equal(readWake(t, latest).Items, want) || readWake(t, latest).HighWaterEntryID <= readWake(t, first).HighWaterEntryID {
		t.Fatalf("later alerts must update the cursor without adding a duplicate pointer: %s -> %s", first.Content, latest.Content)
	}

	// When the original admission commits, a new pending receipt carries the complete latest wake.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	txq := q.WithTx(tx)
	if err := txq.AdmitSubmission(ctx, sqlc.AdmitSubmissionParams{ID: first.ID, AdmittedAt: sql.NullInt64{Int64: 10, Valid: true}}); err != nil {
		t.Fatal(err)
	}
	if err := tasksvc.RequeueTaskWake(ctx, txq, latest, 10); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	requeued := pendingWake(t, q, chat)
	if requeued.ID == first.ID || requeued.Content != latest.Content {
		t.Fatalf("rollover wake = %+v; want new ID and %s", requeued, latest.Content)
	}
	if linked, err := q.TaskForInput(ctx, requeued.ID); err != nil || linked != taskID {
		t.Fatalf("rollover lost its single Task association: %q, %v", linked, err)
	}
	var lastEntry int64
	if err := conn.QueryRowContext(ctx, `SELECT max(id) FROM task_entries`).Scan(&lastEntry); err != nil || lastEntry != readWake(t, requeued).HighWaterEntryID {
		t.Fatalf("rollover must not append Task entries: latest = %d, %v", lastEntry, err)
	}

	// A new Task has a distinct pending slot; neither one touches Main.
	second := createSourceTask(t, events, "two")
	other, err := svc.UpdateTask(ctx, second, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)})
	if err != nil {
		t.Fatal(err)
	}
	next := pendingWake(t, q, other.Task.ResponsibleSessionID.Int64)
	if next.SessionID == requeued.SessionID || next.ID == requeued.ID || !slices.Equal(readWake(t, next).Items, []tasksvc.WakeItem{{TaskKey: "T-2", Reason: tasksvc.WakeAssigned}}) {
		t.Fatalf("new Task must occupy its own slot: %+v", next)
	}
	assertWakeCount(t, conn, 3)
}

func TestUserGetsCrossBotReviewDecisionsOnlyAfterCommit(t *testing.T) {
	conn, q, _ := openBoardTest(t)
	ctx := t.Context()
	var woken []sqlc.Session
	svc := tasksvc.New(conn, func(id int64) {
		c, err := q.GetSession(ctx, id)
		if err != nil || !c.ScopeTaskID.Valid || c.ChannelKey == "main" {
			t.Fatalf("signal must target a committed scoped Session: %+v, %v", c, err)
		}
		wake, err := q.GetUnadmittedTaskWake(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || wake.StopRequested != 0 {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if linked, err := q.TaskForInput(ctx, wake.ID); err != nil || linked != c.ScopeTaskID.String {
			t.Fatalf("pending decision must already have a binding: %q, %v", linked, err)
		}
		woken = append(woken, c)
	})
	task := createBoardTestTask(t, svc, "Review work", tasksvc.StatusInProgress, "reviewer")
	if _, err := svc.PostEntry(ctx, tasksvc.Owner, tasksvc.OriginUser, task.ID,
		tasksvc.PostEntryParams{Kind: tasksvc.KindArtifact, Content: "Build output"}, nil); err != nil {
		t.Fatal(err)
	}
	assertWakeCount(t, conn, 1)
	submitted, err := transitionTaskWithLedger(t, conn, svc, task.ID, scopedActor(t.Context(), t, q, task.ResponsibleSessionID.Int64), tasksvc.OriginTaskWake, tasksvc.StatusInReview)
	if err != nil || len(woken) != 2 || woken[1].ScopeRole != tasksvc.RoleReview || woken[1].BotID != "reviewer" {
		t.Fatalf("want separate Reviewer Session after commit: %+v, %v", woken, err)
	}
	oldReviewer := scopedActor(t.Context(), t, q, woken[1].ID)
	if _, err := svc.Review(ctx, oldReviewer, tasksvc.OriginTaskWake, task.ID, tasksvc.ReviewRequestChanges, submitted.ReviewSeq, "Inspect distinct review evidence"); err != nil {
		t.Fatal(err)
	}
	if len(woken) < 3 || woken[len(woken)-1].ID == task.ResponsibleSessionID.Int64 || woken[len(woken)-1].ScopeGeneration <= task.Generation {
		t.Fatalf("review changes did not start fresh delivery: %+v", woken)
	}
	if _, err := svc.Review(ctx, oldReviewer, tasksvc.OriginTaskWake, task.ID, tasksvc.ReviewRequestChanges, submitted.ReviewSeq, "Replay"); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("retired reviewer wrote again: %v", err)
	}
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
		t.Fatalf("pending wake for Main %d: %v", main, err)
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
