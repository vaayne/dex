package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

func TestUserPromptToolsFollowDreamAndEventScopes(t *testing.T) {
	t.Parallel()
	// Given a Dream Session running with the real engine.
	data, home := t.TempDir(), t.TempDir()
	a, err := Start(t.Context(), Config{DataDir: data, Home: home, FakeModel: true, ToolEnv: map[string]string{"HOME": home}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})

	q := sqlc.New(a.db)
	runDream := func(id, model, input string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if err := q.UpdateBotSettings(ctx, sqlc.UpdateBotSettingsParams{ID: DefaultBotID, Name: "Bot", ModelProvider: "faux", ModelID: model, ThinkingLevel: "off"}); err != nil {
			t.Fatal(err)
		}
		if err := a.bots.sessions.EnqueueDream(ctx, DefaultBotID, id, input); err != nil {
			t.Fatal(err)
		}
		for tick := time.Tick(20 * time.Millisecond); ; {
			receipt, err := q.GetSubmission(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if receipt.Status == "done" {
				return receipt.Answer.String
			}
			if receipt.Status != "pending" {
				t.Fatalf("Dream input %s settled with status %q: %s", id, receipt.Status, receipt.Reason.String)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("Dream input %s has status %q: %v", id, receipt.Status, ctx.Err())
			case <-tick:
			}
		}
	}
	// When the Dream model reports its available tools.
	names := runDream("artifact-permissions", "all-tools", "List your tools.")
	if !strings.Contains(names, "memory_source_read") || strings.Contains(names, "artifact_") || strings.Contains(names, "notify_user") {
		t.Fatalf("Dream tool list: %s", names)
	}
	for _, name := range []string{"prompt_list", "prompt_read", "prompt_create", "prompt_update", "prompt_delete"} {
		if !strings.Contains(names, name) {
			t.Errorf("Dream tool list missing %s: %s", name, names)
		}
	}

	// Then Dream can save a Prompt under its usual tool rules.
	answer := runDream("dream-prompt", "tool", `prompt_create {"name":"dream-brief","body":"Dream library fixture"}`)
	rows, err := q.ListPrompts(t.Context(), "owner")
	if err != nil || len(rows) != 1 || rows[0].Name != "dream-brief" || !strings.HasPrefix(answer, "tool: ") {
		t.Fatalf("Dream create = %q, rows = %+v, error = %v", answer, rows, err)
	}
	saved, err := q.GetPrompt(t.Context(), sqlc.GetPromptParams{ID: rows[0].ID, UserID: "owner"})
	if err != nil || saved.Body != "Dream library fixture" {
		t.Fatalf("Stored Dream Prompt = %+v, error = %v", saved, err)
	}

	// The engine's Event Report and Research profiles still exclude the shared tools.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	options := engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "direct"}, ThinkingLevel: "off"}
	ref, err := a.engine.Create(ctx, DefaultBotID, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{session.EventReportOrigin, session.EventResearchOrigin} {
		sub, err := a.engine.Submit(ctx, ref, engine.Input{
			RequestID: origin, Content: "prompt_list {}", Kind: "message", Origin: origin, Options: options,
		})
		if err != nil {
			t.Fatal(err)
		}
		outcome, err := sub.Wait(ctx)
		if err != nil || !strings.Contains(outcome.Answer, "Tool prompt_list is not available") {
			t.Errorf("%s Prompt call = %q, error = %v", origin, outcome.Answer, err)
		}
	}
}
