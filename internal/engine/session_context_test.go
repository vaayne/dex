package engine

import (
	"context"
	"testing"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/harness"
)

func TestUserInspectsNativeContextAcrossCompactionAndReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := coreEngine(t, Config{ContextWindow: func(context.Context, string) int { return 24000 }})
	opts := coreOptions("bash")
	opts.Instructions = "Use plain text for tool output."
	report := func(ref Ref) ContextReport {
		t.Helper()
		got, err := a.SessionContext(ctx, ref, opts, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Given an empty session and then a turn that calls a tool.
	if got := report(Ref{BotID: "alpha"}); got.ContextWindow != 24000 || got.Tokens <= 0 ||
		!got.Estimated || got.LatestTurn != nil || got.SessionTotals.Turns != 0 {
		t.Fatalf("empty context: %+v", got)
	}
	ref := coreCreate(t, a, "alpha", opts)
	coreWait(t, coreSubmit(t, a, ref, "one", "echo first", "bash"))

	// Both model calls count towards the same turn.
	first := report(ref)
	u := first.SessionTotals
	if u.Turns != 1 || first.LatestTurn == nil || u.Input+u.CacheRead+u.CacheWrite+u.Output <= int(first.Tokens) {
		t.Fatalf("multistep context: %+v", first)
	}
	if len(first.Categories) != 5 || categoryTokens(first.Categories) != first.Tokens {
		t.Fatalf("category breakdown: %+v", first.ContextBreakdown)
	}
	for _, category := range first.Categories {
		if category.Tokens <= 0 {
			t.Fatalf("missing active category: %+v", category)
		}
	}

	// When PiG compacts the active prefix, the original usage stays in history.
	coreWait(t, coreSubmit(t, a, ref, "two", "echo second", "bash"))
	before := report(ref)
	c, err := a.conversation(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Configure(ctx, harness.AgentChange{Compaction: harness.SetTo(durable.CompactionSettings{KeepRecentTokens: new(1)})}); err != nil {
		t.Fatal(err)
	}
	task, err := c.Compact(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WaitForTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	compacted := report(ref)
	if compacted.SessionTotals.Compactions != 1 || compacted.SessionTotals.Turns != 2 ||
		compacted.SessionTotals.Input != before.SessionTotals.Input || !compacted.Estimated ||
		categoryTokens(compacted.Categories) != compacted.Tokens {
		t.Fatalf("compacted context: %+v, before: %+v", compacted, before)
	}

	// Reset clears the active prefix but preserves the session totals.
	if err := a.Reset(ctx, ref, "clear", ""); err != nil {
		t.Fatal(err)
	}
	cleared := report(ref)
	if cleared.SessionTotals.Turns != 2 || cleared.SessionTotals.Compactions != 1 ||
		cleared.SessionTotals.Input != before.SessionTotals.Input || cleared.Tokens >= before.Tokens {
		t.Fatalf("cleared context: %+v, before: %+v", cleared, before)
	}
}
