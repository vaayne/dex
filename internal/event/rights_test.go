package event_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/task"
)

func TestUserCollectsEventsWithoutAttachingToTasks(t *testing.T) {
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
	linkTestObject(ctx, t, conn, "bot", target.ID, "source:"+entry.SubscriptionID, object)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	monID := addTestEventMonitor(ctx, t, conn, "bot", target.ResponsibleSessionID.Int64, "source:"+entry.SubscriptionID, object, entry.Type, "v1", deadline)
	// When an event arrives for the linked object, intake must only collect it.
	if got, err := store.Accept(ctx, entry); err != nil || got.EventID == "" || monitorDueAt(ctx, t, conn, monID) != deadline {
		t.Fatalf("record-only event was routed: %+v, %v", got, err)
	}
	detail, err := tasks.Detail(ctx, target.ID)
	if err != nil || len(detail.Entries) != 1 {
		t.Fatalf("intake changed the Task Timeline: %+v, %v", detail.Entries, err)
	}
}
