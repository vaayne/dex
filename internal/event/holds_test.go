package event_test

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserDecidesHistoricalHeldEventsOnBoard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tasks, conn, woken := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	review, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Review the change"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Other work"})
	if err != nil {
		t.Fatal(err)
	}
	const namespace = "legacy/account"
	bound := event.Object{Type: "proposal", Key: "1"}
	free := event.Object{Type: "proposal", Key: "2"}
	linkTestObject(ctx, t, conn, "bot", other.ID, namespace, tasksvc.Object(bound))
	q := sqlc.New(conn)
	objects, err := json.Marshal([]event.Object{bound, free})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"held-review", "held-dismiss"} {
		if _, err := conn.ExecContext(ctx, `INSERT INTO events
			(id, namespace, event_type, objects, revision, content, source_url, occurred_at, received_at, disposition)
			VALUES (?, ?, 'review', ?, '', 'Original review body', '', 10, 10, 'conflict')`, id, namespace, string(objects)); err != nil {
			t.Fatal(err)
		}
		if err := q.HoldEvent(ctx, sqlc.HoldEventParams{EventID: id, HeldAt: 10}); err != nil {
			t.Fatal(err)
		}
	}

	if listed, err := s.ListHeld(ctx); err != nil || len(listed) != 2 || listed[0].Content != "Original review body" {
		t.Fatalf("Board must list historical held events: %+v, %v", listed, err)
	}
	closed, err := tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.UpdateTask(ctx, closed.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusCancelled)}); err != nil {
		t.Fatal(err)
	}
	if err := s.AttachHeld(ctx, "held-review", "bot", closed.ID); !errors.Is(err, tasksvc.ErrInvalid) {
		t.Fatalf("a closed Task must refuse a held event: %v", err)
	}
	if err := s.AttachHeld(ctx, "held-review", "bot", review.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AttachHeld(ctx, "held-review", "bot", review.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a decided event must not attach again: %v", err)
	}
	if err := s.DismissHeld(ctx, "held-dismiss"); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissHeld(ctx, "held-dismiss"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a dismissed event must not dismiss again: %v", err)
	}
	detail, err := tasks.Detail(ctx, review.ID)
	if err != nil || len(detail.Entries) != 2 || detail.Entries[1].EventID.String != "held-review" ||
		detail.Entries[1].Content != "Original review body" || len(detail.Objects) != 1 || detail.Objects[0].ObjectKey != free.Key {
		t.Fatalf("Task history: %+v, %v", detail, err)
	}
	if len(*woken) != 0 {
		t.Fatalf("an owner decision must not wake a Session: %v", *woken)
	}
	if owner, err := q.FindTaskByObject(ctx, sqlc.FindTaskByObjectParams{Namespace: namespace, ObjectType: bound.Type, ObjectKey: bound.Key}); err != nil || owner.ID != other.ID {
		t.Fatalf("an attach must keep the link of another Task: %+v, %v", owner, err)
	}
	if listed, err := s.ListHeld(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("decided events must leave Board: %+v, %v", listed, err)
	}
}
