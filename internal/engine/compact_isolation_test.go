package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestUserCompactReceiptIsolationAcrossBots(t *testing.T) {
	t.Parallel()
	// Given two bots in one DataDir with distinguishable settled messages.
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, config)
	refA := coreCreate(t, a, "alpha", coreOptions("echo"))
	refB := coreCreate(t, a, "beta", coreOptions("echo"))
	if refA.ID == refB.ID {
		t.Fatalf("alpha and beta share execution ID %d", refA.ID)
	}
	const alphaMarker = "alpha-only-message-marker"
	const betaMarker = "beta-only-message-marker"
	// Seed a first turn, then exceed default KeepRecentTokens (20k) on a second user message so
	// compaction cuts a non-empty prefix at that later user message and lands a native summary.
	alphaContent := alphaMarker + strings.Repeat(" alpha-context-padding", 4200)
	betaContent := betaMarker + strings.Repeat(" beta-context-padding", 4200)
	coreWait(t, coreSubmit(t, a, refA, "input-alpha-1", "alpha seed", "echo"))
	coreWait(t, coreSubmit(t, a, refB, "input-beta-1", "beta seed", "echo"))
	if out := coreWait(t, coreSubmit(t, a, refA, "input-alpha-2", alphaContent, "echo")); out.Status != "done" {
		t.Fatalf("alpha second submit: %+v", out)
	}
	if out := coreWait(t, coreSubmit(t, a, refB, "input-beta-2", betaContent, "echo")); out.Status != "done" {
		t.Fatalf("beta second submit: %+v", out)
	}

	// When both bots compact with the same request ID and different instructions.
	const requestID = "shared-compact-request"
	const instructionsA = "keep alpha details"
	const instructionsB = "keep beta details"
	input := Input{Options: coreOptions("echo")}
	if err := a.Compact(t.Context(), refA, instructionsA, requestID, input); err != nil {
		t.Fatalf("alpha compact: %v", err)
	}
	if err := a.Compact(t.Context(), refB, instructionsB, requestID, input); err != nil {
		t.Fatalf("beta compact with same request ID: %v", err)
	}
	// Then same-argument replays succeed and changed instructions are rejected per bot.
	if err := a.Compact(t.Context(), refA, instructionsA, requestID, input); err != nil {
		t.Fatalf("alpha replay compact: %v", err)
	}
	if err := a.Compact(t.Context(), refB, instructionsB, requestID, input); err != nil {
		t.Fatalf("beta replay compact: %v", err)
	}
	if err := a.Compact(t.Context(), refA, "changed alpha instructions", requestID, input); err == nil {
		t.Fatal("alpha changed instructions reused the compact request ID")
	}
	if err := a.Compact(t.Context(), refB, "changed beta instructions", requestID, input); err == nil {
		t.Fatal("beta changed instructions reused the compact request ID")
	}

	// Reading beta's execution ID under alpha's BotID is rejected without leaking beta.
	assertForeignHistoryDenied := func(bots *Bots) {
		t.Helper()
		betaOwnHistory, err := bots.History(t.Context(), refB, 1<<60, 100)
		if err != nil {
			t.Fatalf("beta own history: %v", err)
		}
		betaMarkerVisible := false
		for _, item := range betaOwnHistory.Items {
			if strings.Contains(item.Text, betaMarker) {
				betaMarkerVisible = true
				break
			}
		}
		if !betaMarkerVisible {
			t.Fatal("beta history does not expose beta marker before cross-bot check")
		}
		foreignHistory, err := bots.History(t.Context(), Ref{BotID: refA.BotID, ID: refB.ID}, 1<<60, 100)
		if err == nil {
			t.Fatalf("alpha BotID read beta execution ID without error: %+v", foreignHistory.Items)
		}
		for _, item := range foreignHistory.Items {
			if strings.Contains(item.Text, betaMarker) || strings.Contains(item.Output, betaMarker) {
				t.Fatalf("cross-bot History leaked beta content: %+v", item)
			}
		}
	}
	assertForeignHistoryDenied(a)

	// Only a landed native pi.compaction entry projects as Boundary=compaction with empty Status;
	// pending, queued, and outcome-note (failed/nothing) boundaries carry a non-empty Status.
	waitSettledCompactions := func(ctx context.Context, bots *Bots) {
		t.Helper()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		lastStatuses := [2][]string{}
		for {
			allLandedOnce := true
			for i, ref := range []Ref{refA, refB} {
				history, err := bots.History(ctx, ref, 1<<60, 100)
				if err != nil {
					if ctx.Err() != nil {
						t.Fatalf("landed native compactions did not settle before deadline: statuses=%v lastErr=%v", lastStatuses, err)
					}
					t.Fatalf("history for %s: %v", ref.BotID, err)
				}
				landed := 0
				statuses := []string{}
				for _, item := range history.Items {
					if item.Boundary == "compaction" {
						statuses = append(statuses, fmt.Sprintf("%s(status=%q)", item.Kind, item.Status))
						if item.Status == "" {
							landed++
						}
					}
				}
				lastStatuses[i] = statuses
				if len(statuses) > 1 {
					t.Fatalf("duplicate compaction boundaries for %s: %v", ref.BotID, statuses)
				}
				if len(statuses) != 1 || landed != 1 {
					allLandedOnce = false
				}
			}
			if allLandedOnce {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("landed native compactions not settled once per bot: statuses=%v err=%v", lastStatuses, ctx.Err())
			case <-tick.C:
			}
		}
	}

	// Both compactions settle with exactly one compaction each before restart.
	waitCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	waitSettledCompactions(waitCtx, a)

	// When the engine closes and reopens on the same DataDir, replays remain idempotent.
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	reopened := coreEngine(t, config)
	if err := reopened.Compact(t.Context(), refA, instructionsA, requestID, input); err != nil {
		t.Fatalf("restart alpha replay compact: %v", err)
	}
	if err := reopened.Compact(t.Context(), refB, instructionsB, requestID, input); err != nil {
		t.Fatalf("restart beta replay compact: %v", err)
	}
	reopenWaitCtx, reopenCancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer reopenCancel()
	waitSettledCompactions(reopenWaitCtx, reopened)
	assertForeignHistoryDenied(reopened)
}
