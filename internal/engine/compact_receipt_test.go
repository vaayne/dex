package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

func TestUserCannotMoveTheRunnerDuringManualCompaction(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	started := make(chan struct{}, 1)
	// Keep a real compaction active so the idle check runs before the task ends.
	gate := &Extension{Name: "compact-gate", Hooks: []durable.HookRegistration{
		harness.Hook(harness.CompactionTask, &harness.CompactionHooks{BeforeCompact: func(taskCtx context.Context, _ harness.CompactionRequest, _ harness.HookApi) (*harness.CompactionDecision, error) {
			started <- struct{}{}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-taskCtx.Done():
				return nil, taskCtx.Err()
			}
		}}),
	}}
	a := coreEngine(t, Config{Extensions: func(context.Context, ExtensionRuntime) ExtensionSet {
		return ExtensionSet{Before: map[string][]*Extension{"local-compaction": {gate}}}
	}})
	ref := coreCreate(t, a, "alpha", coreOptions("section"))
	other := coreCreate(t, a, "alpha", coreOptions("echo"))
	for _, word := range []string{"alpha", "bravo", "charlie", "delta"} {
		coreWait(t, coreSubmit(t, a, ref, word, strings.Repeat(word+" ", 30000/(len(word)+1)), "section"))
	}
	if err := a.Compact(ctx, ref, "keep", "independent", Input{Options: coreOptions("section")}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("manual compaction did not start")
	}
	if err := a.CheckIdle(ctx, ref); err != nil {
		t.Fatalf("compaction should have no live generation or Inbox item: %v", err)
	}
	if err := a.SessionRunnerChangeIdle(ctx, ref); !errors.Is(err, ErrBusy) {
		t.Fatalf("Runner change during compaction: %v", err)
	}
	if err := a.SessionRunnerChangeIdle(ctx, other); err != nil {
		t.Fatalf("compaction blocked a different Session: %v", err)
	}
}

func TestUserNativeCompactReceiptRunsAndReplaysOnce(t *testing.T) {
	t.Parallel()
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, config)
	ref := coreCreate(t, a, "alpha", coreOptions("echo"))
	coreWait(t, coreSubmit(t, a, ref, "input", "hello", "echo"))
	input := Input{Options: coreOptions("echo")}
	if err := a.Compact(t.Context(), ref, "keep", "same", input); err != nil {
		t.Fatalf("first compact: %v", err)
	}
	if err := a.Compact(t.Context(), ref, "keep", "same", input); err != nil {
		t.Fatalf("replay compact: %v", err)
	}
	if err := a.Compact(t.Context(), ref, "changed", "same", input); err == nil {
		t.Fatal("changed instructions reused the native compact ID")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		history, err := a.History(ctx, ref, 1<<60, 100)
		if err != nil {
			t.Fatal(err)
		}
		settled := 0
		for _, item := range history.Items {
			if item.Boundary == "compaction" && item.Status != "pending" {
				settled++
			}
		}
		if settled > 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("compaction did not settle: %+v", history.Items)
		case <-tick.C:
		}
	}
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	reopened := coreEngine(t, config)
	if err := reopened.Compact(t.Context(), ref, "keep", "same", input); err != nil {
		t.Fatalf("restart replay compact: %v", err)
	}
	history, err := reopened.History(t.Context(), ref, 1<<60, 100)
	if err != nil {
		t.Fatal(err)
	}
	compactions := 0
	for _, item := range history.Items {
		if item.Boundary == "compaction" {
			compactions++
		}
	}
	if compactions != 1 {
		t.Fatalf("compaction items = %d; history=%+v", compactions, history.Items)
	}
}
