package harness

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserClaudeToolHistoryAfterReopen(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a local Claude provider and a tool that fails once.
	var requests, executions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"thinking","thinking":"inspect","signature":"opaque-1"},{"type":"tool_use","id":"call_1","name":"inspect","input":{}}],"stop_reason":"tool_use"}`)
			return
		}
		for _, field := range []string{`"signature":"opaque-1"`, `"thinking":"inspect"`, `"tool_use_id":"call_1"`, `"is_error":true`, "unavailable"} {
			if !strings.Contains(string(raw), field) {
				t.Errorf("missing %s in %s", field, raw)
			}
		}
		fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"continued"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	var id durable.ConversationID
	// When a fresh runtime reopens the same SQLite history for the next turn.
	for _, prompt := range []string{"start", "after restart"} {
		func() {
			store, err := sqlite.Open(ctx, path, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))
			models := ai.CreateModels()
			defer models.Close()
			stream, err := ai.ProviderStream(ai.APIAnthropicMessages)
			if err != nil {
				t.Fatal(err)
			}
			models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{ID: "local", BaseURL: srv.URL, API: stream, Models: []*ai.Model{{ID: "test", ProviderMeta: ai.ProviderMetadata{API: ai.APIAnthropicMessages}}}}))
			reg := CreateRegistry()
			if err := reg.Install(&durable.Extension{Name: "local", Tools: []*durable.ToolRegistration{{Name: "inspect", Parameters: durable.JSONObject{"type": "object"}, Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				executions.Add(1)
				return Error("failed", "unavailable"), nil
			}}}}); err != nil {
				t.Fatal(err)
			}
			h, err := OpenHarness(ctx, store, Options{Registry: reg, Models: models})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))
			var conv Conversation
			if id == 0 {
				change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "local", ModelID: "test"})}
				conv, err = h.CreateConversation(ctx, ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &change})
			} else {
				conv, err = h.Conversation(ctx, id)
			}
			if err != nil {
				t.Fatal(err)
			}
			id = conv.ID()
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText(prompt)})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := sub.Wait(ctx); err != nil || got.Status != durable.SubmissionDone {
				t.Fatalf("turn %q: %+v %v", prompt, got, err)
			}
		}()
	}
	// Then both continuations carry the original blocks without another tool execution.
	if requests.Load() != 3 || executions.Load() != 1 {
		t.Fatalf("requests=%d executions=%d", requests.Load(), executions.Load())
	}
}
