package harness_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserAbortBlockedTaskWithoutDependencies(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var ran atomic.Int32
	registry := harness.CreateRegistry()
	task := &harness.TaskDefinition{
		Name: "blocked_job", Revision: 1,
		Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "work"}, nil },
		Phases: map[string]harness.TaskPhase{
			"work": func(context.Context, durable.RawTask, harness.TaskRuntime) (harness.TaskChange, error) {
				ran.Add(1)
				return complete("done"), nil
			},
		},
	}
	if err := registry.Install(&durable.Extension{Name: "blocked", Tasks: []durable.AnyTask{task}}); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))
	h, err := harness.OpenHarness(ctx, store, harness.Options{
		Registry: registry,
		Resolve: func(context.Context, durable.ConversationID) (harness.Dependencies, error) {
			return harness.Dependencies{}, harness.ErrDependencyUnavailable
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))
	id := startCustom(ctx, t, h, task)
	h.Resume()
	inspection, err := h.Inspect(ctx)
	if err != nil || len(inspection.Tasks) != 1 || inspection.Tasks[0].Blocked != "dependency_unavailable" {
		t.Fatalf("blocked task = %+v, %v", inspection, err)
	}
	wake, err := h.Wake(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if wake.Active || wake.At != nil {
		t.Fatalf("blocked task made the harness runnable: %+v", wake)
	}
	if got, err := h.GetTask(ctx, id); err != nil || got == nil || got.State.Status != durable.TaskPending {
		t.Fatalf("blocked task executed before dependencies: %+v, %v", got, err)
	}
	if _, err := h.AbortTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	settled, err := h.WaitForTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if settled.State.Outcome == nil || settled.State.Outcome.Status != durable.OutcomeOrphaned ||
		settled.State.Outcome.Reason == nil || *settled.State.Outcome.Reason != "dependency_unavailable" {
		t.Fatalf("aborted blocked outcome = %+v", settled.State.Outcome)
	}
	if ran.Load() != 0 {
		t.Fatalf("blocked task ran %d times", ran.Load())
	}
}
