package engine

import (
	"context"
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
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
	if snapshots, err := a.ContextSnapshots(ctx, ref); err != nil || len(snapshots) != 0 {
		t.Fatalf("snapshots after compaction: %d, %v", len(snapshots), err)
	}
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
	if snapshots, err := a.ContextSnapshots(ctx, ref); err != nil || len(snapshots) != 0 {
		t.Fatalf("snapshots after reset: %d, %v", len(snapshots), err)
	}
	if cleared.SessionTotals.Turns != 2 || cleared.SessionTotals.Compactions != 1 ||
		cleared.SessionTotals.Input != before.SessionTotals.Input || cleared.Tokens >= before.Tokens {
		t.Fatalf("cleared context: %+v, before: %+v", cleared, before)
	}
}

func TestUserSessionUsageCacheMatchesColdScanAcrossTurnBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := coreEngine(t, Config{ContextWindow: func(context.Context, string) int { return 24000 }})
	opts := coreOptions("echo")
	ref := coreCreate(t, a, "alpha", opts)
	conv, err := a.conversation(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	appendEntry := func(d durable.EntryDraft) {
		t.Helper()
		if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			return tx.AppendEntry(conv.ID(), d)
		}); err != nil {
			t.Fatal(err)
		}
	}
	checkMatchesCold := func(label string) {
		t.Helper()
		warm, err := a.SessionContext(ctx, ref, opts, nil)
		if err != nil {
			t.Fatalf("%s warm: %v", label, err)
		}
		a.mu.Lock()
		delete(a.usageCache, ref)
		a.mu.Unlock()
		cold, err := a.SessionContext(ctx, ref, opts, nil)
		if err != nil {
			t.Fatalf("%s cold: %v", label, err)
		}
		if !reflect.DeepEqual(warm.SessionTotals, cold.SessionTotals) || !reflect.DeepEqual(warm.LatestTurn, cold.LatestTurn) {
			t.Fatalf("%s mismatch:\nwarm=%+v latest=%+v\ncold=%+v latest=%+v",
				label, warm.SessionTotals, warm.LatestTurn, cold.SessionTotals, cold.LatestTurn)
		}
	}

	// Step 1: mid-turn tool-use assistant call (must stay open in cache, not finalize!).
	appendEntry(durable.EntryDraft{Kind: "dex.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("run")}}})
	appendEntry(durable.EntryDraft{Kind: "pi.assistant", Model: []ai.Message{ai.AssistantMessage{
		StopReason: ai.StopReasonToolUse,
		Usage:      ai.Usage{Input: 100, Output: 20, CacheRead: 50},
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "calling tool"}},
	}}})
	checkMatchesCold("mid-turn-1")

	// Step 2: repeat with no new entries.
	checkMatchesCold("mid-turn-repeat")

	// Step 3: finish the same turn; must still count as 1 turn total.
	appendEntry(durable.EntryDraft{Kind: "pi.assistant", Model: []ai.Message{ai.AssistantMessage{
		StopReason: ai.StopReasonStop,
		Usage:      ai.Usage{Input: 120, Output: 30, CacheRead: 80},
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done"}},
	}}})
	checkMatchesCold("turn-finished")
	got, err := a.SessionContext(ctx, ref, opts, nil)
	if err != nil || got.SessionTotals.Turns != 1 {
		t.Fatalf("expected 1 merged turn, got %+v err=%v", got.SessionTotals, err)
	}

	// Step 4: error turn followed by next user message closes error turn.
	appendEntry(durable.EntryDraft{Kind: "dex.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("fail")}}})
	appendEntry(durable.EntryDraft{Kind: "pi.assistant", Model: []ai.Message{ai.AssistantMessage{
		StopReason: ai.StopReasonError,
		Usage:      ai.Usage{Input: 10, Output: 5},
	}}})
	checkMatchesCold("error-open")
	appendEntry(durable.EntryDraft{Kind: "dex.user", Model: []ai.Message{ai.UserMessage{Content: ai.UserText("next")}}})
	checkMatchesCold("after-error-next-user")

	// Step 5: CLI compaction note (with and without outcome).
	okNote, err := durable.ToJSONValue(compactionNote{})
	if err != nil {
		t.Fatal(err)
	}
	failNote, err := durable.ToJSONValue(compactionNote{Outcome: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	appendEntry(durable.EntryDraft{Kind: compactionNoteKind, Data: okNote})
	appendEntry(durable.EntryDraft{Kind: compactionNoteKind, Data: failNote})
	checkMatchesCold("cli-compaction-notes")

	// Step 6: reset preserves totals.
	appendEntry(durable.EntryDraft{Kind: durable.ResetEntry.Kind, HeadSelf: true})
	checkMatchesCold("after-reset")
}

func TestUserCannotExpandUnverifiedSnapshotText(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := coreEngine(t, Config{})
	ref := coreCreate(t, a, "alpha", coreOptions("echo"))
	conv, err := a.conversation(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	// A matching key alone does not establish that the text is public.
	const marker = "PRIVATE_SNAPSHOT_FIXTURE"
	system := ai.SystemMessage{Sections: ai.OrderedSections{
		{Name: "dex-guide", Value: new("<dex-guide>\n" + dexGuide + marker + "\n</dex-guide>")},
		{Name: marker, Value: new(marker)},
	}, ToolsAdded: []ai.ToolSchema{{Name: marker, Description: marker, Parameters: ai.JSONObject{"example": marker}}}}
	if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
		return tx.AppendEntry(conv.ID(), durable.EntryDraft{Kind: durable.SystemEntry.Kind, Model: []ai.Message{system}})
	}); err != nil {
		t.Fatal(err)
	}
	snapshots, err := a.ContextSnapshots(ctx, ref)
	if err != nil || len(snapshots) != 1 || len(snapshots[0].Sections) != 2 || len(snapshots[0].Tools) != 1 || snapshots[0].AfterInput != nil {
		t.Fatalf("missing unattributed snapshot: %v", err)
	}
	raw, err := json.Marshal(snapshots)
	if err != nil || strings.Contains(string(raw), marker) || snapshots[0].Sections[0].Content != nil {
		t.Error("unverified text exposed")
	}
}
