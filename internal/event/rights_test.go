package event_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/event"
	"github.com/recally-io/dex/internal/task"
)

func TestUserGetsOnlyTheGrantedEventEffects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, tasks, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	// Given a linked object with an open wait.
	target, err := tasks.CreateTask(ctx, task.Owner, task.OriginUser, task.CreateTaskParams{AssigneeBotID: "bot", Title: "Target"})
	if err != nil {
		t.Fatal(err)
	}
	entry := batchEvent("linked")
	object := task.Object(entry.Objects[0])
	if err := tasks.BindObject(ctx, "bot", target.ID, entry.Namespace, object, &task.Wait{Namespace: entry.Namespace, Object: object, Type: entry.Type, AfterAt: 1}); err != nil {
		t.Fatal(err)
	}
	// A create-only event on the linked object cannot resolve its wait.
	entry.CreateTask, entry.ResolveWait, entry.TaskBotID, entry.Title = true, false, "bot", "New"
	if got, err := store.Accept(ctx, entry); err != nil || got.TaskID != target.ID || got.ResolvedWaits != 0 {
		t.Fatalf("create-only event: %+v, %v", got, err)
	}
	// A resolve-only event cannot create a Task, even with a route to a bot.
	unmatched := batchEvent("unmatched")
	unmatched.CreateTask, unmatched.ResolveWait, unmatched.TaskBotID = false, true, "bot"
	if got, err := store.Accept(ctx, unmatched); err != nil || got.TaskID != "" {
		t.Fatalf("resolve-only event: %+v, %v", got, err)
	}
	entry.ReceiptKey, entry.ChangeKey = "resolve", "resolve"
	entry.CreateTask, entry.ResolveWait = false, true
	if got, err := store.Accept(ctx, entry); err != nil || got.ResolvedWaits != 1 {
		t.Fatalf("resolve-only event on a linked object: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "tasks", 1)
}

func TestUserCannotApplyHeadEvidenceWithoutOneAuthorizedObject(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, _, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	entry := batchEvent("snapshot")
	entry.Revision, entry.HeadObservedAt = "head", entry.OccurredAt
	entry.ResolveWait = false
	if _, err := store.Accept(ctx, entry); !errors.Is(err, event.ErrInvalid) {
		t.Fatalf("record-only input supplied authority for the head: %v", err)
	}
	entry.ResolveWait = true
	entry.Objects = append(entry.Objects, event.Object{Type: "issue", Key: "another"})
	if _, err := store.Accept(ctx, entry); !errors.Is(err, event.ErrInvalid) {
		t.Fatalf("multi-object input supplied authority for the head: %v", err)
	}
	assertRowCount(ctx, t, conn, "events", 0)
	assertRowCount(ctx, t, conn, "event_receipts", 0)
}
