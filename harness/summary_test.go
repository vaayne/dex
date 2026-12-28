package harness_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestIndependentCompaction(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "summary.sqlite")
	models := ai.CreateModels()
	defer models.Close()
	response := func(text string) ai.AssistantMessage {
		m := aitest.AssistantMessage(text, aitest.AssistantMessageOptions{})
		m.Usage = ai.Usage{Input: 12, Output: 4, Reasoning: new(2), Cost: ai.UsageCost{Total: 0.25}}
		return m
	}
	provider := aitest.NewProvider(aitest.Config{ProviderID: "fixture", Models: []aitest.ModelDefinition{{ID: "small", ContextWindow: 64000}}, TokensPerSecond: 100000})
	provider.SetResponses([]aitest.ResponseStep{response("old answer"), response("recent answer"), response(""), aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, opts ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
		if opts.SessionID != "compact-session" {
			return ai.AssistantMessage{}, fmt.Errorf("unexpected summary session %q", opts.SessionID)
		}
		prompt := fmt.Sprint(tc.Messages())
		if !strings.Contains(prompt, "old answer") || !strings.Contains(prompt, "remember fruits") || strings.Contains(prompt, "recent answer") || strings.Contains(prompt, "session_search") {
			return ai.AssistantMessage{}, fmt.Errorf("unexpected summary input %q", prompt)
		}
		return response("remember apples"), nil
	})})
	models.SetProvider(provider.Provider())
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := harness.OpenHarness(ctx, db, harness.Options{Models: models, ModelSessionID: func(durable.ConversationID) string { return "compact-session" }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Close(context.WithoutCancel(ctx)); err != nil {
			t.Error(err)
		}
	}()
	c, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "fixture", ModelID: "small"}), Compaction: harness.SetTo(durable.CompactionSettings{KeepRecentTokens: new(1)})}})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"apples", "recent"} {
		s, err := c.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText(text)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	failed, err := c.Compact(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.WaitForTask(ctx, failed)
	if err != nil || receipt.State.Outcome.Status != durable.OutcomeFailed {
		t.Fatalf("empty summary: %+v %v", receipt, err)
	}
	before, err := c.Context(ctx, nil)
	if err != nil || before.Head != nil {
		t.Fatalf("failed summary advanced the head: %+v %v", before.Head, err)
	}
	task, err := c.Compact(ctx, &harness.CompactionInput{Reason: durable.CompactionManual, Instructions: new("remember fruits")})
	if err != nil {
		t.Fatal(err)
	}
	result, err := h.WaitForTask(ctx, task)
	if err != nil || result.State.Outcome.Status != durable.OutcomeCompleted {
		t.Fatalf("summary: %+v %v", result.State.Outcome, err)
	}
	view, err := c.Context(ctx, nil)
	text := fmt.Sprint(view.Messages)
	if err != nil || view.Head == nil || !strings.Contains(text, "remember apples") || !strings.Contains(text, "recent answer") || strings.Contains(text, "old answer") {
		t.Fatalf("context: %s %v", text, err)
	}
	fork, err := c.Fork(ctx, view.Head.ID, harness.ConversationCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if own, err := fork.Usage(ctx); err != nil || len(own.Models) != 0 {
		t.Fatalf("fork inherited spend: %+v %v", own, err)
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	restarted := taskDatabase(ctx, t, path, harness.CreateRegistry())
	totals, err := restarted.Usage(ctx)
	u := totals.Models["fixture/small"]
	if err != nil || u.Input != 48 || u.Output != 16 || u.Reasoning == nil || *u.Reasoning != 8 || u.Cost.Total != 1 {
		t.Fatalf("ledger: %+v %v", totals, err)
	}
}
