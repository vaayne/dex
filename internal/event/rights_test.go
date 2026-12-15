package event_test

import (
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/task"
)

func TestUserGetsOnlyTheGrantedEventEffects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, tasks, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	// Given a linked object with an open wait.
	target, err := tasks.CreateTask(ctx, task.Owner, db.SourceUser, task.CreateTaskParams{AssigneeBotID: "bot", Title: "Target"})
	if err != nil {
		t.Fatal(err)
	}
	entry := batchEvent("linked")
	object := task.Object(entry.Objects[0])
	linkTestObject(ctx, t, conn, "bot", target.ID, entry.Namespace, object)
	addTestWait(ctx, t, conn, "bot", target.ID, task.Wait{Namespace: entry.Namespace, Object: object, Type: entry.Type, AfterAt: 1})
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
