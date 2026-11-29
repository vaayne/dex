package task_test

import (
	"errors"
	"testing"

	"github.com/recally-io/dex/internal/task"
)

func TestUserAddsWaitOnlyToTheTaskThatOwnsTheObject(t *testing.T) {
	t.Parallel()
	_, _, svc := openBoardTest(t)
	ctx := t.Context()
	owner := createBoardTestTask(t, svc, "Review changes", task.StatusReady, "")
	other := createBoardTestTask(t, svc, "Other work", task.StatusReady, "")
	const namespace = "test/account"
	object := task.Object{Type: "proposal", Key: "1"}
	wait := task.Wait{Namespace: namespace, Type: "review", Object: object, AfterAt: 1, Alert: true}

	// Given the Owner links the object, only that Task can wait on it.
	if err := svc.LinkObject(ctx, "assignee", owner.ID, namespace, object); err != nil {
		t.Fatal(err)
	}
	if err := svc.LinkObject(ctx, "assignee", other.ID, namespace, object); !errors.Is(err, task.ErrObjectConflict) {
		t.Fatalf("expected object conflict, got %v", err)
	}
	if err := svc.AddWait(ctx, "assignee", other.ID, wait); !errors.Is(err, task.ErrObjectConflict) {
		t.Fatalf("expected wait conflict, got %v", err)
	}
	if err := svc.AddWait(ctx, "assignee", owner.ID, wait); err != nil {
		t.Fatal(err)
	}
	if detail, err := svc.Detail(ctx, owner.ID); err != nil || len(detail.Objects) != 1 || len(detail.Waits) != 1 {
		t.Fatalf("expected one linked object and one wait: %+v, %v", detail, err)
	}
	if detail, err := svc.Detail(ctx, other.ID); err != nil || len(detail.Objects) != 0 || len(detail.Waits) != 0 {
		t.Fatalf("conflict must not add an object or a wait: %+v, %v", detail, err)
	}
}
