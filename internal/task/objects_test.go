package task_test

import (
	"errors"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/task"
)

func TestUserAddsWaitOnlyToTheTaskThatOwnsTheObject(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	owner := createBoardTestTask(t, svc, "Review changes", task.StatusInProgress, "")
	other := createBoardTestTask(t, svc, "Other work", task.StatusInProgress, "")
	const namespace = "test/account"
	object := task.Object{Type: "proposal", Key: "1"}
	now := time.Now().UnixMilli()
	wait := task.Wait{
		Namespace: namespace, Type: "review", Object: object, Revision: "v1",
		Deadline: now + time.Hour.Milliseconds(),
	}

	// Given the Owner links the object to owner, another Task cannot claim it or register a wait on it.
	if n, err := q.LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{
		BotID: "assignee", TaskID: owner.ID, Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key,
	}); err != nil || n != 1 {
		t.Fatalf("link owner object: %d, %v", n, err)
	}
	if n, err := q.LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{
		BotID: "assignee", TaskID: other.ID, Namespace: namespace, ObjectType: object.Type, ObjectKey: object.Key,
	}); err != nil || n != 0 {
		t.Fatalf("expected object link conflict (0 rows), got %d, %v", n, err)
	}

	otherConv, err := q.GetSession(ctx, other.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	otherSub, err := q.GetUnadmittedTaskWake(ctx, otherConv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitLedger(ctx, t, conn, svc, func(_ *sqlc.Queries, l *task.Ledger) error {
		_, err := l.RegisterWait(ctx, otherConv, otherSub, wait, now)
		return err
	}); !errors.Is(err, task.ErrObjectConflict) {
		t.Fatalf("expected ErrObjectConflict for other task, got %v", err)
	}

	ownerConv, err := q.GetSession(ctx, owner.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	ownerSub, err := q.GetUnadmittedTaskWake(ctx, ownerConv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitLedger(ctx, t, conn, svc, func(_ *sqlc.Queries, l *task.Ledger) error {
		_, err := l.RegisterWait(ctx, ownerConv, ownerSub, wait, now)
		return err
	}); err != nil {
		t.Fatalf("RegisterWait on owner task failed: %v", err)
	}

	if detail, err := svc.Detail(ctx, owner.ID); err != nil || len(detail.Objects) != 1 || len(detail.Waits) != 1 {
		t.Fatalf("expected one linked object and one wait: %+v, %v", detail, err)
	}
	if detail, err := svc.Detail(ctx, other.ID); err != nil || len(detail.Objects) != 0 || len(detail.Waits) != 0 {
		t.Fatalf("conflict must not add an object or a wait: %+v, %v", detail, err)
	}
}
