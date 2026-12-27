package harness

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

type claudeBlock = map[string]any

type claudeMessage struct {
	Role    string        `json:"role"`
	Content []claudeBlock `json:"content"`
}

func claudeReply(w http.ResponseWriter, sse bool, blocks []claudeBlock, stop string) {
	if !sse {
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, claudeBlock{"type": "message", "role": "assistant", "content": blocks, "stop_reason": stop})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(event claudeBlock) {
		b, _ := json.Marshal(event)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	send(claudeBlock{"type": "message_start", "message": claudeBlock{"id": "msg", "model": "test", "role": "assistant"}})
	for i, b := range blocks {
		kind := b["type"]
		start := claudeBlock{"type": kind}
		var deltas []claudeBlock
		switch kind {
		case "thinking":
			start["thinking"] = ""
			signature := b["signature"].(string)
			deltas = []claudeBlock{{"type": "thinking_delta", "thinking": b["thinking"]}, {"type": "signature_delta", "signature": signature[:2]}, {"type": "signature_delta", "signature": signature[2:]}}
		case "text":
			start["text"] = ""
			deltas = []claudeBlock{{"type": "text_delta", "text": b["text"]}}
		case "tool_use":
			start = b
			deltas = []claudeBlock{{"type": "input_json_delta", "partial_json": "{}"}}
		}
		send(claudeBlock{"type": "content_block_start", "index": i, "content_block": start})
		for _, d := range deltas {
			send(claudeBlock{"type": "content_block_delta", "index": i, "delta": d})
		}
		send(claudeBlock{"type": "content_block_stop", "index": i})
	}
	send(claudeBlock{"type": "message_delta", "delta": claudeBlock{"stop_reason": stop}})
	send(claudeBlock{"type": "message_stop"})
}

func TestUserClaudeToolHistoryAfterReopen(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%t", sse), func(t *testing.T) {
			t.Parallel()
			testClaudeHistory(t, sse)
		})
	}
}

func testClaudeHistory(t *testing.T, sse bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a local Claude provider that retries a failed tool and ends with a signed answer.
	replies := [][]claudeBlock{
		{{"type": "thinking", "thinking": "inspect\nfirst", "signature": "opaque-1"}, {"type": "tool_use", "id": "call_1", "name": "inspect", "input": claudeBlock{}}},
		{{"type": "thinking", "thinking": "retry", "signature": "opaque-2"}, {"type": "tool_use", "id": "call_2", "name": "inspect", "input": claudeBlock{}}},
		{{"type": "thinking", "thinking": "finish", "signature": "opaque-3"}, {"type": "text", "text": "continued"}},
		{{"type": "text", "text": "done"}},
	}
	want := []claudeMessage{
		{"user", []claudeBlock{{"type": "text", "text": "start"}}},
		{"assistant", replies[0]},
		{"user", []claudeBlock{{"type": "tool_result", "tool_use_id": "call_1", "is_error": true, "content": "<harness>\n[error] unavailable\n</harness>"}}},
		{"assistant", replies[1]},
		{"user", []claudeBlock{{"type": "tool_result", "tool_use_id": "call_2", "content": "available"}}},
		{"assistant", replies[2]},
		{"user", []claudeBlock{{"type": "text", "text": "after restart"}}},
	}
	var requests, executions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(requests.Add(1)) - 1
		if i >= len(replies) {
			t.Errorf("unexpected request %d", i)
			http.Error(w, "extra request", http.StatusBadRequest)
			return
		}
		var req struct {
			Stream   bool            `json:"stream"`
			Messages []claudeMessage `json:"messages"`
		}
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			t.Error(err)
			return
		}
		if !req.Stream || !reflect.DeepEqual(req.Messages, want[:2*i+1]) {
			t.Errorf("request %d: %+v, want %+v", i, req, want[:2*i+1])
		}
		stop := "tool_use"
		if i >= 2 {
			stop = "end_turn"
		}
		claudeReply(w, sse, replies[i], stop)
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
			defer func() {
				if err := store.Close(context.WithoutCancel(ctx)); err != nil {
					t.Errorf("close SQLite: %v", err)
				}
			}()
			models := localClaudeModels(t, srv.URL)
			defer models.Close()
			reg := CreateRegistry()
			if err := reg.Install(&durable.Extension{Name: "local", Tools: []*durable.ToolRegistration{{Name: "inspect", Parameters: durable.JSONObject{"type": "object"}, Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				if executions.Add(1) == 1 {
					return Error("failed", "unavailable"), nil
				}
				return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "available"}}}, nil
			}}}}); err != nil {
				t.Fatal(err)
			}
			h, err := OpenHarness(ctx, store, Options{Registry: reg, Models: models})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := h.Close(context.WithoutCancel(ctx)); err != nil {
					t.Errorf("close runtime: %v", err)
				}
			}()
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
	// Then reopening does not execute either call again.
	if requests.Load() != 4 || executions.Load() != 2 {
		t.Fatalf("requests=%d executions=%d", requests.Load(), executions.Load())
	}
}

func TestUserClaudeInterleavedThinking(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%t", sse), func(t *testing.T) {
			t.Parallel()
			// Given two signed thoughts interleaved with two tool calls.
			blocks := []claudeBlock{
				{"type": "thinking", "thinking": "one", "signature": "first-signature"},
				{"type": "tool_use", "id": "a", "name": "read", "input": claudeBlock{}},
				{"type": "thinking", "thinking": "two", "signature": "second-signature"},
				{"type": "tool_use", "id": "b", "name": "read", "input": claudeBlock{}},
			}
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					claudeReply(w, sse, blocks, "tool_use")
					return
				}
				var req struct {
					Stream   bool            `json:"stream"`
					Messages []claudeMessage `json:"messages"`
				}
				if err := json.UnmarshalRead(r.Body, &req); err != nil {
					t.Error(err)
					return
				}
				want := []claudeMessage{
					{"user", []claudeBlock{{"type": "text", "text": "go"}}},
					{"assistant", blocks},
					{"user", []claudeBlock{{"type": "tool_result", "tool_use_id": "a", "content": "a"}, {"type": "tool_result", "tool_use_id": "b", "content": "b"}}},
				}
				if req.Stream != sse || !reflect.DeepEqual(req.Messages, want) {
					t.Errorf("interleaved request: %+v", req)
				}
				claudeReply(w, sse, []claudeBlock{{"type": "text", "text": "ok"}}, "end_turn")
			}))
			defer srv.Close()
			models := localClaudeModels(t, srv.URL)
			defer models.Close()
			model := models.GetModel("local", "test")
			req := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			run := func() *ai.AssistantMessage {
				if sse {
					return models.StreamSimple(t.Context(), model, req).Result()
				}
				return models.CompleteSimple(t.Context(), model, req)
			}
			// When RelayKit converts the response, a lossy layout must fail before continuation.
			first := run()
			if !sse {
				if first.StopReason != ai.StopReasonError || !strings.Contains(first.ErrorMessage, "unsupported signed thinking layout") || requests.Load() != 1 {
					t.Fatalf("JSON: %+v", first)
				}
				return
			}
			if first.StopReason != ai.StopReasonToolUse {
				t.Fatalf("SSE: %+v", first)
			}
			req.Messages = append(req.Messages, *first)
			for _, id := range []string{"a", "b"} {
				req.Messages = append(req.Messages, ai.ToolResultMessage{ToolCallID: id, ToolName: "read", Content: ai.UserContentBlocks{ai.TextContent{Text: id}}})
			}
			// Then the next request must contain both signed blocks in their original positions.
			if next := run(); next.StopReason != ai.StopReasonStop || requests.Load() != 2 {
				t.Fatalf("first=%+v next=%+v", first, next)
			}
		})
	}
}

func localClaudeModels(t *testing.T, endpoint string) *ai.Models {
	t.Helper()
	stream, err := ai.ProviderStream(ai.APIAnthropicMessages)
	if err != nil {
		t.Fatal(err)
	}
	models := ai.CreateModels()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "local", BaseURL: endpoint, API: stream,
		Models: []*ai.Model{{ID: "test", ProviderMeta: ai.ProviderMetadata{API: ai.APIAnthropicMessages}}},
	}))
	return models
}
