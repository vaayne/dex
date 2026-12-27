package harness_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestHostWakeAndReadOnly(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var clock atomic.Int64
	clock.Store(100)
	path := filepath.Join(t.TempDir(), "wake.db")
	registry := harness.CreateRegistry()
	task := &harness.TaskDefinition{Name: "alarm", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "sleep"}, nil },
		Phases: map[string]harness.TaskPhase{
			"sleep": func(context.Context, durable.RawTask, harness.TaskRuntime) (harness.TaskChange, error) {
				return func(durable.Tx) (durable.TaskState[any, any], error) {
					return durable.TaskState[any, any]{Status: durable.TaskSleeping, Until: new(150.0), Checkpoint: new(any(durable.JSONObject{"phase": "done"}))}, nil
				}, nil
			},
			"done": func(_ context.Context, r durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
				return complete(rt.Now() == 150 && r.State.Wake.Reason == durable.WakeTime), nil
			},
		}}
	if err := registry.Install(&durable.Extension{Name: "clock", Tasks: []durable.AnyTask{task}}); err != nil {
		t.Fatal(err)
	}
	wakes := make(chan harness.Wake, 16)
	open := func(readOnly bool) harness.Harness {
		db, err := sqlite.Open(ctx, path, sqlite.Options{ReadOnly: readOnly})
		if err != nil {
			t.Fatal(err)
		}
		h, err := harness.OpenHarness(ctx, db, harness.Options{Registry: registry, ReadOnly: readOnly, Now: func() float64 { return float64(clock.Load()) },
			OnWake: func(w harness.Wake) {
				if readOnly {
					t.Error("read-only wake")
				}
				wakes <- w
			},
			SetTimer: func(time.Duration, func()) func() { t.Error("unexpected timer"); return func() {} },
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := h.Close(context.WithoutCancel(ctx)); err != nil {
				t.Error(err)
			}
		})
		return h
	}
	h := open(false)
	id := startCustom(ctx, t, h, task)
	h.Resume()
	waitAlarm := func() {
		t.Helper()
		for {
			select {
			case wake := <-wakes:
				if wake.At != nil && *wake.At == 150 && !wake.Active {
					return
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitAlarm()
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	viewer := open(true)
	var readOnly *durable.ReadOnlySessionError
	if _, err := viewer.CreateConversation(ctx, harness.ConversationCreateOptions{}); !errors.As(err, &readOnly) {
		t.Fatalf("write: %v", err)
	}
	if err := viewer.WaitForIdle(ctx); !errors.As(err, &readOnly) {
		t.Fatalf("idle: %v", err)
	}
	if wake, err := viewer.Wake(ctx); err != nil || wake.Active || wake.At != nil {
		t.Fatalf("viewer: %+v %v", wake, err)
	}
	if record, err := viewer.GetTask(ctx, id); err != nil || record.State.Status != durable.TaskSleeping {
		t.Fatalf("record: %+v %v", record, err)
	}
	if err := viewer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	h = open(false)
	waitAlarm()
	clock.Store(150)
	h.Resume()
	if err := h.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	record, err := h.GetTask(ctx, id)
	if err != nil || record.State.Outcome == nil || record.State.Outcome.Result == nil || *record.State.Outcome.Result != true {
		t.Fatalf("alarm: %+v %v", record, err)
	}
}

func TestDocumentSubscription(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h := taskDatabase(ctx, t, filepath.Join(t.TempDir(), "doc.db"), harness.CreateRegistry())
	c, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	address := durable.DocumentAddress{Kind: "pi.agent", Scope: durable.DocumentRecordScope{Kind: durable.ScopeConversation, ConversationID: c.ID()}}
	watch, err := h.WatchDocument(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if err := c.Configure(ctx, harness.AgentChange{Instructions: harness.SetTo("visible")}); err != nil {
		t.Fatal(err)
	}
	select {
	case doc := <-watch.Changes:
		if doc == nil || doc.Value["instructions"] != "visible" {
			t.Fatalf("document: %+v", doc)
		}
		doc.Value["instructions"] = "mutated"
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	current, err := h.Snapshot(ctx, address, durable.CurrentDocumentPoint)
	if err != nil || current.Value["instructions"] != "visible" {
		t.Fatalf("snapshot: %+v %v", current, err)
	}
	watch.Close()
	if _, open := <-watch.Changes; open {
		t.Fatal("subscription still open")
	}
}
