package tools

import (
	"errors"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserEventConditionUsesTrustedCurrentHeadAndRejectsStaleAcceptance(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	row, err := s.tasks.CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Verify required CI", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	key := tasksvc.FormatKey(row.Number)
	const ns, condition = "repo/fixture", "required_checks_passed"
	object := tasksvc.Object{Type: "pull", Key: "42"}
	if err := s.tasks.LinkObject(ctx, "assignee", row.ID, ns, object); err != nil {
		t.Fatal(err)
	}
	other := tasksvc.Object{Type: "pull", Key: "43"}
	if err := s.tasks.LinkObject(ctx, "assignee", row.ID, ns, other); err != nil {
		t.Fatal(err)
	}
	producer := event.New(conn, s.tasks)
	observe := func(receipt, head string, at int64, trusted bool) event.Receipt {
		t.Helper()
		e, err := producer.Accept(ctx, event.Event{
			Namespace: ns, ReceiptKey: receipt, ChangeKey: receipt, Type: condition, Revision: head,
			OccurredAt: at, Objects: []event.Object{event.Object(object)}, ResolveWait: trusted, Content: "Upstream check result",
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	// One already observed authorized fact is sufficient; record-only input does not supersede it.
	observe("initial", "old-head", 100, true)
	observe("record-only", "untrusted-head", 101, false)
	c := scopedToolCall(t.Context(), t, conn, row, tasksvc.RoleDelivery, "wait-ci")
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		t.Fatal(err)
	}
	conv, source, err := caller(ctx, q, c)
	if err != nil {
		t.Fatal(err)
	}
	row, err = q.GetTask(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	ledger := tasksvc.NewLedger(q)
	row, err = ledger.RegisterWait(ctx, tasksvc.BotForInput(conv, source), tasksvc.OriginTaskWake, row, tasksvc.Wait{
		Namespace: ns, Type: condition, Object: object, Revision: "old-head", Deadline: now.Add(time.Hour).UnixMilli(),
	}, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tasksvc.ComputeBlockers(ctx, q, row); err != nil || len(got) != 0 {
		t.Fatalf("the existing trusted observation must resolve the exact-head condition: %+v, %v", got, err)
	}
	if _, err := ledger.RegisterWait(ctx, tasksvc.BotForInput(conv, source), tasksvc.OriginTaskWake, row, tasksvc.Wait{
		Namespace: ns, Type: condition, Object: other, Revision: "different-head", Deadline: now.Add(time.Hour).UnixMilli(),
	}, now.UnixMilli()); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("incompatible acceptance target was accepted: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s.tasks.Notify(ledger)
	c.Key += "/evidence"
	e, err := s.Post(ctx, c, TaskPostArgs{ID: key, Content: "Required checks inspected"})
	if err != nil {
		t.Fatal(err)
	}
	if first := observe("new-head", "new-head", 200, true); first.ResolvedWaits != 1 || !first.Alerted {
		t.Fatalf("single trusted observation did not resolve the updated head: %+v", first)
	}
	if earlier := observe("older-arrival", "old-head", 110, true); earlier.ResolvedWaits != 0 || earlier.Alerted {
		t.Fatalf("older arrival changed the current wait: %+v", earlier)
	}
	if duplicate := observe("new-head", "new-head", 200, true); !duplicate.Duplicate || duplicate.Alerted {
		t.Fatalf("duplicate changed the current wait: %+v", duplicate)
	}
	current, err := sqlc.New(conn).GetTask(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := TaskUpdateArgs{ID: key, Status: "done", Result: "Verified CI", Evidence: []int64{e.Seq}, ExpectedRevision: current.Revision, CheckedRevision: "old-head"}
	c.Key += "/stale"
	if _, err := s.Update(ctx, c, a); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("stale required checks established acceptance: %v", err)
	}
	c.Key += "/stale-evidence"
	a.CheckedRevision = "new-head"
	if _, err := s.Update(ctx, c, a); !errors.Is(err, tasksvc.ErrInvalid) {
		t.Fatalf("evidence from the old head satisfied current acceptance: %v", err)
	}
	c.Key += "/fresh-evidence"
	fresh, err := s.Post(ctx, c, TaskPostArgs{ID: key, Content: "Checks verified on new-head"})
	if err != nil {
		t.Fatal(err)
	}
	current, err = sqlc.New(conn).GetTask(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.Key += "/current"
	a.CheckedRevision, a.ExpectedRevision, a.Evidence = "new-head", current.Revision, []int64{fresh.Seq}
	if done, err := s.Update(ctx, c, a); err != nil || done.Status != "done" {
		t.Fatalf("verified the current head: %+v, %v", done, err)
	}
}
