package task_test

import (
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/task"
)

func TestUserLinksObjectOnlyToOneTask(t *testing.T) {
	t.Parallel()
	_, q, svc := openBoardTest(t)
	ctx := t.Context()
	owner := createBoardTestTask(t, svc, "Review changes", task.StatusInProgress, "")
	other := createBoardTestTask(t, svc, "Other work", task.StatusInProgress, "")
	const namespace = "test/account"
	object := task.Object{Type: "proposal", Key: "1"}

	// Given the Owner links the object to owner, another Task cannot claim it.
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

	if detail, err := svc.Detail(ctx, owner.ID); err != nil || len(detail.Objects) != 1 {
		t.Fatalf("expected one linked object: %+v, %v", detail, err)
	}
	if detail, err := svc.Detail(ctx, other.ID); err != nil || len(detail.Objects) != 0 {
		t.Fatalf("conflict must not add an object: %+v, %v", detail, err)
	}
}
