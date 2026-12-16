package event_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/task"
)

func TestUserGetsOnlyTheGrantedEventEffects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, tasks, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	// Given a linked object with an active event Monitor.
	target, err := tasks.CreateTask(ctx, task.Owner, db.SourceUser, task.CreateTaskParams{AssigneeBotID: "bot", Title: "Target", Status: task.StatusInProgress})
	if err != nil {
		t.Fatal(err)
	}
	entry := batchEvent("linked")
	entry.Revision = "v1"
	object := task.Object(entry.Objects[0])
	linkTestObject(ctx, t, conn, "bot", target.ID, entry.Namespace, object)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	monID := addTestEventMonitor(ctx, t, conn, "bot", target.ResponsibleSessionID.Int64, entry.Namespace, object, entry.Type, "v1", deadline)
	// A create-only event on the linked object cannot match the event Monitor.
	entry.CreateTask, entry.ResolveWait, entry.TaskBotID, entry.Title = true, false, "bot", "New"
	if got, err := store.Accept(ctx, entry); err != nil || got.TaskID != target.ID || monitorDueAt(ctx, t, conn, monID) != deadline {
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
	if got, err := store.Accept(ctx, entry); err != nil || monitorDueAt(ctx, t, conn, monID) >= deadline {
		t.Fatalf("resolve-only event on a linked object: %+v, %v", got, err)
	}
	assertRowCount(ctx, t, conn, "tasks", 1)
}
