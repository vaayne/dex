package harness_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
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

// Change the live registry while the first node's owned conversations are read.
type graphStore struct {
	durable.Storage
	onScan func()
}

func (s graphStore) ScanConversations(ctx context.Context, q durable.ConversationQuery, limit int, cursor durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
	if q.OwnerTaskID != nil {
		s.onScan()
	}
	return s.Storage.ScanConversations(ctx, q, limit, cursor)
}

func TestTaskGraphRegistryChanges(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "graph.db")
	reg := harness.CreateRegistry()
	job := &harness.TaskDefinition{Name: "job", Revision: 2, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "run"}, nil }, Phases: map[string]harness.TaskPhase{
		"run": func(context.Context, durable.RawTask, harness.TaskRuntime) (harness.TaskChange, error) {
			return complete("unexpected"), nil
		},
	}}
	h := taskDatabase(ctx, t, path, reg)
	ids := []durable.TaskID{startCustom(ctx, t, h, job), startCustom(ctx, t, h, job)}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	older := *job
	older.Revision = 1
	ext := &durable.Extension{Name: "older", Tasks: []durable.AnyTask{&older}}
	if err := reg.Install(ext); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err = harness.OpenHarness(ctx, graphStore{db, sync.OnceFunc(func() { reg.Uninstall(ext) })}, harness.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))
	subctx, stop := context.WithCancel(ctx)
	defer stop()
	watch, err := h.WatchTaskGraph(subctx)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	check := func(g harness.TaskGraph, want string) {
		t.Helper()
		for _, id := range ids {
			if n, ok := g.Tasks[id]; !ok || n.Blocked != want {
				t.Fatalf("want %s for both jobs, got %+v", want, g.Tasks)
			}
		}
	}
	check(watch.Snapshot, "task_too_old")
	next := func() harness.TaskGraph {
		t.Helper()
		select {
		case g, ok := <-watch.Changes:
			if !ok {
				t.Fatal("watch closed")
			}
			return g
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return harness.TaskGraph{}
	}
	check(next(), "missing_task")
	// Leave the reader idle while the registry publishes several revisions.
	newer := *job
	newer.Revision = 3
	newer.Migrate = func(any, durable.JSONObject, int) (any, durable.JSONObject, error) {
		return nil, nil, errors.New("unsupported checkpoint")
	}
	for range 8 {
		if err := reg.Install(ext); err != nil {
			t.Fatal(err)
		}
		reg.Uninstall(ext)
	}
	if err := reg.Install(&durable.Extension{Name: "newer", Tasks: []durable.AnyTask{&newer}}); err != nil {
		t.Fatal(err)
	}
	for {
		g := next()
		reason := g.Tasks[ids[0]].Blocked
		check(g, reason)
		if reason == "" {
			break
		}
	}
	h.Resume()
	// Migration failures change the graph even though the transaction rolls back.
	for {
		g := next()
		if g.Tasks[ids[0]].Blocked == "migration_failed" && g.Tasks[ids[1]].Blocked == "migration_failed" {
			break
		}
	}
	for _, id := range ids {
		if _, err := h.AbortTask(ctx, id); err != nil {
			t.Fatal(err)
		}
		res, err := h.WaitForTask(ctx, id)
		if err != nil || res.State.Outcome.Status != durable.OutcomeOrphaned || res.State.Outcome.Reason == nil || *res.State.Outcome.Reason != "migration_failed" {
			t.Fatalf("abort: %+v %v", res.State.Outcome, err)
		}
	}
	for g := next(); len(g.Tasks) > 0; g = next() {
		for _, node := range g.Tasks {
			if node.State.Status == durable.TaskTerminal {
				t.Fatal("terminal task remained visible")
			}
		}
	}
	stop()
	select {
	case _, ok := <-watch.Changes:
		if ok {
			t.Fatal("watch still open after cancellation")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestCustomTaskFaultAbortsChild(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"error", "panic", "restart_limit"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "fault.db")
			reg := harness.CreateRegistry()
			started := make(chan struct{})
			aborted := make(chan durable.TaskID, 1)
			task := &harness.TaskDefinition{Name: "job", Revision: 1, Start: func(input any) (durable.JSONObject, error) { return durable.JSONObject{"phase": input}, nil },
				Abort: func(_ context.Context, r durable.RawTask, _ harness.TaskRuntime) error { aborted <- r.ID; return nil }}
			task.Phases = map[string]harness.TaskPhase{
				"input": func(_ context.Context, r durable.RawTask, _ harness.TaskRuntime) (harness.TaskChange, error) {
					return func(tx durable.Tx) (durable.TaskState[any, any], error) {
						_, err := tx.CreateTask(task, "child", durable.TaskOptions{Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByTask, TaskID: r.ID}})
						return durable.TaskState[any, any]{Status: durable.TaskPending, Checkpoint: new(any(durable.JSONObject{"phase": "fail"}))}, err
					}, nil
				},
				"child": func(_ context.Context, r durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
					return func(durable.Tx) (durable.TaskState[any, any], error) {
						return durable.TaskState[any, any]{Status: durable.TaskSleeping, Until: new(rt.Now() + 60000), Checkpoint: r.State.Checkpoint}, nil
					}, nil
				},
				"fail": func(ctx context.Context, _ durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
					switch reason {
					case "panic":
						panic("broken phase")
					case "restart_limit":
						for {
							children, err := rt.OwnedTasks(ctx)
							if err != nil {
								return nil, err
							}
							if len(children) == 1 && children[0].State.Status == durable.TaskSleeping {
								break
							}
							select {
							case <-ctx.Done():
								return nil, ctx.Err()
							case <-time.After(time.Millisecond):
							}
						}
						close(started)
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return nil, errors.New("broken phase")
				},
			}
			if err := reg.Install(&durable.Extension{Name: "jobs", Tasks: []durable.AnyTask{task}}); err != nil {
				t.Fatal(err)
			}
			h := taskDatabase(ctx, t, path, reg)
			id := startCustom(ctx, t, h, task)
			h.Resume()
			if reason == "restart_limit" {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if err := h.Close(ctx); err != nil {
					t.Fatal(err)
				}
				db, err := sqlite.Open(ctx, path, sqlite.Options{})
				if err != nil {
					t.Fatal(err)
				}
				h, err = harness.OpenHarness(ctx, db, harness.Options{Registry: reg, Settings: func() *harness.Settings { return &harness.Settings{RestartLimit: 1} }})
				if err != nil {
					t.Fatal(err)
				}
				defer h.Close(context.WithoutCancel(ctx))
				h.Resume()
			}
			result, err := h.WaitForTask(ctx, id)
			if err != nil || result.State.Outcome.Status != durable.OutcomeFaulted {
				t.Fatalf("parent: %+v %v", result, err)
			}
			if reason == "restart_limit" && result.State.Outcome.Error.Detail.(durable.JSONObject)["reason"] != reason {
				t.Fatalf("fault: %+v", result.State.Outcome.Error)
			}
			select {
			case child := <-aborted:
				r, err := h.GetTask(ctx, child)
				if err != nil || r.Owner == nil || *r.Owner != id || r.State.Status != durable.TaskTerminal || r.State.Outcome.Status != durable.OutcomeAborted {
					t.Fatalf("child: %+v %v", r, err)
				}
			default:
				t.Fatal("parent faulted before child Abort hook")
			}
		})
	}
}
