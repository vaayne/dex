package harness

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	cm "github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestCodemodeHostTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, code string }{
		{"cpu", "for (;;) {}"},
		{"nested", "await tools.wait({})"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var workers atomic.Int32
			sandbox, err := cm.NewSandbox(cm.SandboxOptions{TimeoutMs: 750, AcquireWorker: func() (func(), error) {
				workers.Add(1)
				return func() { workers.Add(-1) }, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer sandbox.Close()
			reg := CreateRegistry()
			if err := reg.Install(cm.CreateExtension(cm.ToolOptions{Sandbox: sandbox})); err != nil {
				t.Fatal(err)
			}
			var stopped atomic.Bool
			wait := &durable.ToolRegistration{Name: "wait", Parameters: ai.JSONObject{"type": "object"}, Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				<-ctx.Done()
				stopped.Store(true)
				return durable.ToolExecutionResult{}, ctx.Err()
			}}
			if err := reg.Install(&durable.Extension{Name: "actions", Tools: []*durable.ToolRegistration{wait}}); err != nil {
				t.Fatal(err)
			}
			models := ai.CreateModels()
			defer models.Close()
			provider := aitest.NewProvider(aitest.Config{ProviderID: "fixture", Models: []aitest.ModelDefinition{{ID: "test"}}, TokensPerSecond: 100000})
			call := func(id, code string) ai.AssistantMessage {
				return aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall(cm.ToolName, ai.JSONObject{"code": code}, &aitest.ToolCallOptions{ID: id})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)})
			}
			provider.SetResponses([]aitest.ResponseStep{call("slow", tc.code), call("reuse", "return 42"), aitest.AssistantMessage("done", aitest.AssistantMessageOptions{})})
			models.SetProvider(provider.Provider())
			db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close(context.WithoutCancel(ctx))
			h, err := OpenHarness(ctx, db, Options{Registry: reg, Models: models})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))
			conv, err := h.CreateConversation(ctx, ConversationCreateOptions{Agent: &AgentChange{Model: SetTo(durable.ModelRef{Provider: "fixture", ModelID: "test"})}})
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("run")})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sub.Wait(ctx); err != nil {
				t.Fatalf("host timeout did not settle the submission: %v", err)
			}
			if err := conv.WaitForIdle(ctx); err != nil {
				t.Fatal(err)
			}
			if time.Since(started) > 5*time.Second {
				t.Fatal("host deadline exceeded")
			}
			state, err := h.Inspect(ctx)
			if err != nil || len(state.Tasks) != 0 || workers.Load() != 0 || stopped.Load() != (tc.name == "nested") {
				t.Fatalf("tasks=%d workers=%d nested stopped=%t err=%v", len(state.Tasks), workers.Load(), stopped.Load(), err)
			}
			history, err := conv.Context(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			var results []ai.ToolResultMessage
			for _, msg := range history.Messages {
				if tr, ok := msg.(ai.ToolResultMessage); ok {
					results = append(results, tr)
				}
			}
			if len(results) != 2 || results[0].ToolCallID != "slow" || !results[0].IsError || !strings.Contains(ai.ContentText(results[0].Content), context.DeadlineExceeded.Error()) || results[1].ToolCallID != "reuse" || results[1].IsError || !strings.Contains(ai.ContentText(results[1].Content), "42") {
				t.Fatalf("tool history: %+v", results)
			}
		})
	}
}
