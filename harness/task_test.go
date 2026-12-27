package harness_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func taskDatabase(ctx context.Context, t *testing.T, path string, registry harness.Registry) harness.Harness {
	t.Helper()
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := harness.OpenHarness(ctx, db, harness.Options{Registry: registry})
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

func startCustom(ctx context.Context, t *testing.T, h harness.Harness, task durable.AnyTask) durable.TaskID {
	t.Helper()
	c, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.Commit(ctx, func(tx durable.Tx) (any, error) {
		return tx.CreateTask(task, "input", durable.TaskOptions{ConversationID: new(c.ID()), Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByConversation}})
	})
	if err != nil {
		t.Fatal(err)
	}
	return id.(durable.TaskID)
}

func complete(value any) harness.TaskChange {
	return func(durable.Tx) (durable.TaskState[any, any], error) {
		return durable.TaskState[any, any]{Status: durable.TaskTerminal, Outcome: &durable.TaskOutcome[any]{Status: durable.OutcomeCompleted, Result: &value}}, nil
	}
}

func TestCustomTaskRecovery(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "custom.db")
	registry := harness.CreateRegistry()
	started := make(chan struct{})
	task := &harness.TaskDefinition{Name: "job", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "work"}, nil }, Phases: map[string]harness.TaskPhase{
		"work": func(ctx context.Context, _ durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
			if _, err := rt.MemoCandidate(ctx, "once", "saved"); err != nil {
				return nil, err
			}
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	ext := &durable.Extension{Name: "jobs", Tasks: []durable.AnyTask{task}}
	changes := 0
	stop := registry.Subscribe(func() { changes++; _ = registry.Snapshot() })
	if err := registry.Install(ext); err != nil {
		t.Fatal(err)
	}
	if err := registry.Install(&durable.Extension{Name: "other", Tasks: ext.Tasks}); err == nil {
		t.Fatal("duplicate accepted")
	}
	h := taskDatabase(ctx, t, path, registry)
	id := startCustom(ctx, t, h, task)
	h.Resume()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	snapshot := registry.Snapshot()
	registry.Uninstall(ext)
	stop()
	if snapshot.Task("job") != task || registry.Snapshot().Task("job") != nil || changes != 2 {
		t.Fatal("unexpected registry lifecycle")
	}
	h = taskDatabase(ctx, t, path, registry)
	h.Resume()
	blocked := func(want string) {
		t.Helper()
		state, err := h.Inspect(ctx)
		if err != nil || len(state.Tasks) != 1 || state.Tasks[0].Blocked != want {
			t.Fatalf("expected %s: %+v, %v", want, state, err)
		}
	}
	blocked("missing_task")
	next := &harness.TaskDefinition{Name: "job", Revision: 2, Start: task.Start, Phases: map[string]harness.TaskPhase{
		"resume": func(ctx context.Context, record durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
			if record.Restarts != 1 || record.Input != "migrated" {
				return nil, fmt.Errorf("bad migration: %+v", record)
			}
			value, err := rt.MemoCandidate(ctx, "once", "overwritten")
			return complete(value), err
		},
	}}
	v2 := &durable.Extension{Name: "v2", Tasks: []durable.AnyTask{next}}
	if err := registry.Install(v2); err != nil {
		t.Fatal(err)
	}
	blocked("migration_failed")
	registry.Uninstall(v2)
	fixed := *next
	fixed.Migrate = func(input any, cp durable.JSONObject, v int) (any, durable.JSONObject, error) {
		if v != 1 || cp["phase"] != "work" || input != "input" {
			return nil, nil, errors.New("bad source")
		}
		return "migrated", durable.JSONObject{"phase": "resume"}, nil
	}
	if err := registry.Install(&durable.Extension{Name: "v3", Tasks: []durable.AnyTask{&fixed}}); err != nil {
		t.Fatal(err)
	}
	result, err := h.WaitForTask(ctx, id)
	if err != nil || result.Version != 2 || result.State.Outcome.Result == nil || *result.State.Outcome.Result != "saved" || changes != 2 {
		t.Fatalf("result: %+v, %v", result, err)
	}
}

func TestCustomTaskOwnsChild(t *testing.T) {
	t.Parallel()
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprint(abort), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			started := make(chan durable.TaskID, 1)
			registry := harness.CreateRegistry()
			task := &harness.TaskDefinition{Name: "tree", Revision: 1, Start: func(input any) (durable.JSONObject, error) { return durable.JSONObject{"phase": input}, nil }}
			task.Phases = map[string]harness.TaskPhase{
				"input": func(_ context.Context, parent durable.RawTask, _ harness.TaskRuntime) (harness.TaskChange, error) {
					return func(tx durable.Tx) (durable.TaskState[any, any], error) {
						id, err := tx.CreateTask(task, "child", durable.TaskOptions{Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByTask, TaskID: parent.ID}})
						return durable.TaskState[any, any]{Status: durable.TaskWaiting, On: []durable.TaskID{id}, Policy: durable.JoinAllSettled, Checkpoint: new(any(durable.JSONObject{"phase": "join"}))}, err
					}, nil
				},
				"child": func(ctx context.Context, r durable.RawTask, _ harness.TaskRuntime) (harness.TaskChange, error) {
					started <- r.ID
					if abort {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return complete("child done"), nil
				},
				"join": func(ctx context.Context, r durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
					owned, err := rt.OwnedTasks(ctx)
					if err != nil {
						return nil, err
					}
					if len(owned) != 1 || r.State.Wake.Ended[0] != owned[0].ID {
						return nil, fmt.Errorf("children: %+v", owned)
					}
					return complete(*owned[0].State.Outcome.Result), nil
				},
			}
			if err := registry.Install(&durable.Extension{Name: "tree", Tasks: []durable.AnyTask{task}}); err != nil {
				t.Fatal(err)
			}
			h := taskDatabase(ctx, t, filepath.Join(t.TempDir(), "tree.db"), registry)
			id := startCustom(ctx, t, h, task)
			h.Resume()
			var child durable.TaskID
			select {
			case child = <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if abort {
				if _, err := h.AbortTask(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			for _, tid := range []durable.TaskID{id, child} {
				result, err := h.WaitForTask(ctx, tid)
				if err != nil {
					t.Fatal(err)
				}
				out := result.State.Outcome
				if abort && out.Status != durable.OutcomeAborted || !abort && (out.Result == nil || *out.Result != "child done") {
					t.Fatalf("task %d: %+v", tid, out)
				}
			}
		})
	}
}
