package ai_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserReceivesJSONProviderResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		api  ai.API
		body string
	}{
		{ai.APIOpenAICompletions, `{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`},
		{ai.APIOpenAIResponses, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`},
		{ai.APIAnthropicMessages, `{"type":"message","role":"assistant","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`},
	} {
		t.Run(string(tc.api), func(t *testing.T) {
			// Given a provider that returns a complete JSON response.
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				var body map[string]any
				if err != nil || json.Unmarshal(raw, &body) != nil || body["model"] != "test" || body["stream"] != false || r.Header.Get("Accept") != "application/json" {
					t.Errorf("non-stream request: %s", raw)
				}
				for _, want := range []string{"call-123", "find", "image/png", "YWJj", "result-123"} {
					if !strings.Contains(string(raw), want) {
						t.Errorf("missing %s in %s", want, raw)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			models := relayModels(t, tc.api, srv.URL)
			// When the caller asks for a completion.
			model := models.GetModel("local", "test")
			model.Capabilities.SupportsImages = true
			got := models.CompleteSimple(t.Context(), model, ai.Context{
				Tools: []ai.ToolSchema{{Name: "find", Parameters: ai.JSONObject{"type": "object"}}},
				Messages: []ai.Message{
					ai.UserMessage{Content: ai.UserContentBlocks{ai.TextContent{Text: "hi"}, ai.ImageContent{MimeType: "image/png", Data: "YWJj"}}},
					ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "call-123", Name: "find", Arguments: ai.JSONObject{"x": "foo"}}}},
					ai.ToolResultMessage{ToolCallID: "call-123", ToolName: "find", IsError: true, Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "result-123"}}},
				}})
			// Then text and usage reach the caller. Only Claude has a tool error flag.
			if tc.api != ai.APIAnthropicMessages && (len(got.Diagnostics) == 0 || got.Diagnostics[len(got.Diagnostics)-1]["path"] != "isError") {
				t.Fatalf("missing tool error diagnostic: %+v", got)
			}
			if got.StopReason != ai.StopReasonStop || len(got.Content) != 1 || got.Content[0] != (ai.TextContent{Text: "hello"}) || got.Usage.Input != 3 || got.Usage.Output != 2 {
				t.Fatalf("result = %+v", got)
			}
		})
	}
}

func TestUserRelayReportsLossAndRejectsTruncatedStreams(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		api  ai.API
		body string
		loss bool
	}{
		{"truncated", ai.APIOpenAIResponses, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n", false},
		{"provider error", ai.APIOpenAICompletions, "data: {\"error\":{\"message\":\"failed\"}}\n\n", false},
		{"hosted tool", ai.APIAnthropicMessages, `data: {"type":"message_start","message":{"id":"msg","model":"test"}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","name":"web_search","id":"srv","input":{}}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}

`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Given a provider with a partial or lossy response.
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			models := relayModels(t, tc.api, srv.URL)
			// When the caller consumes the stream.
			got := models.StreamSimple(t.Context(), models.GetModel("local", "test"), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}).Result()
			// Then missing terminal events fail and unsupported tools produce diagnostics.
			if tc.loss {
				if len(got.Diagnostics) == 0 || got.Diagnostics[0]["code"] != "hosted_tool_unrepresentable" {
					t.Fatalf("lost diagnostics: %+v", got)
				}
			} else if got.StopReason != ai.StopReasonError {
				t.Fatalf("unsafe completion: %+v", got)
			}
		})
	}
}

func TestUserRelayPreservesThinkingAndCacheUsage(t *testing.T) {
	t.Parallel()
	// Given a Claude response with separate cached and uncached input.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"type":"message_start","message":{"id":"msg","model":"claude","usage":{"input_tokens":4,"cache_read_input_tokens":8,"cache_creation_input_tokens":3}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"check"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}

data: {"type":"message_stop"}

`)
	}))
	defer srv.Close()
	models := relayModels(t, ai.APIAnthropicMessages, srv.URL)
	// When the stream completes, the assistant retains the thinking delta and usage.
	got := models.StreamSimple(t.Context(), models.GetModel("local", "test"), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}).Result()
	if got.StopReason != ai.StopReasonStop || len(got.Content) != 1 || got.Content[0] != (ai.ThinkingContent{Thinking: "check"}) || got.Usage.Input != 4 || got.Usage.CacheRead != 8 || got.Usage.CacheWrite != 3 || got.Usage.Output != 7 || got.Usage.TotalTokens != 22 {
		t.Fatalf("thinking and usage = %+v", got)
	}
}

func TestUserReceivesJSONToolCalls(t *testing.T) {
	t.Parallel()
	for api, body := range map[ai.API]string{
		ai.APIOpenAICompletions: `{"choices":[{"message":{"role":"assistant","tool_calls":[{"type":"function","id":"call_1","function":{"name":"find","arguments":"{\"q\":\"ok\"}"}}]},"finish_reason":"tool_calls"}]}`,
		ai.APIOpenAIResponses:   `{"status":"completed","output":[{"type":"function_call","name":"find","call_id":"call_1","arguments":"{\"q\":\"ok\"}"}]}`,
		ai.APIAnthropicMessages: `{"type":"message","role":"assistant","content":[{"type":"tool_use","name":"find","id":"call_1","input":{"q":"ok"}}],"stop_reason":"tool_use"}`,
	} {
		t.Run(string(api), func(t *testing.T) {
			// Given one complete provider tool call.
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, body)
			}))
			defer srv.Close()
			models := relayModels(t, api, srv.URL)
			// When the server sends JSON in response to a streaming request.
			got := models.StreamSimple(t.Context(), models.GetModel("local", "test"), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("find")}}}).Result()
			// Then the native tool receives the same ID, name, and arguments.
			if got.StopReason != ai.StopReasonToolUse || len(got.Content) != 1 {
				t.Fatalf("tool result = %+v", got)
			}
			call, ok := got.Content[0].(ai.ToolCall)
			if !ok || call.ID != "call_1" || call.Name != "find" || call.Arguments["q"] != "ok" {
				t.Fatalf("tool = %+v", got.Content)
			}
		})
	}
}

func relayModels(t *testing.T, api ai.API, baseURL string) *ai.Models {
	t.Helper()
	streams, err := ai.ProviderStream(api)
	if err != nil {
		t.Fatal(err)
	}
	models := ai.CreateModels()
	t.Cleanup(func() { models.Close() })
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "local", BaseURL: baseURL, API: streams,
		Models: []*ai.Model{{ID: "test", ProviderMeta: ai.ProviderMetadata{API: api}}},
	}))
	return models
}

func TestUserClaudeToolContinuation(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			// Given a signed thought and a tool request from the provider.
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Stream   bool  `json:"stream"`
					Messages []any `json:"messages"`
				}
				if err := json.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
					return
				}
				if body.Stream != stream {
					t.Errorf("stream=%t want %t", body.Stream, stream)
				}
				if len(body.Messages) > 1 {
					var want []any
					if err := json.Unmarshal([]byte(`[
						{"role":"user","content":[{"type":"text","text":"go"}]},
						{"role":"assistant","content":[{"type":"thinking","thinking":"check","signature":"sig-1"},{"type":"tool_use","id":"tool_1","name":"read","input":{"x":1}}]},
						{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","is_error":true,"content":"failed-read"}]}
					]`), &want); err != nil {
						t.Error(err)
						return
					}
					if !reflect.DeepEqual(body.Messages, want) {
						t.Errorf("continuation: %+v", body.Messages)
					}
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						for _, event := range []string{
							`{"type":"message_start","message":{"id":"msg2","model":"test"}}`,
							`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
							`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"retry"}}`,
							`{"type":"content_block_stop","index":0}`,
							`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, `{"type":"message_stop"}`,
						} {
							fmt.Fprintf(w, "data: %s\n\n", event)
						}
						return
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"retry"}],"stop_reason":"end_turn"}`)
					return
				}
				if !stream {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"thinking","thinking":"check","signature":"sig-1"},{"type":"tool_use","id":"tool_1","name":"read","input":{"x":1}}],"stop_reason":"tool_use"}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, event := range []string{
					`{"type":"message_start","message":{"id":"msg","model":"test"}}`,
					`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"check"}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-"}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"1"}}`,
					`{"type":"content_block_stop","index":0}`,
					`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_1","name":"read","input":{}}}`,
					`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}}`,
					`{"type":"content_block_stop","index":1}`,
					`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, `{"type":"message_stop"}`} {
					fmt.Fprintf(w, "data: %s\n\n", event)
				}
			}))
			defer srv.Close()
			models := relayModels(t, ai.APIAnthropicMessages, srv.URL)
			req := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			model := models.GetModel("local", "test")
			var got *ai.AssistantMessage
			if stream {
				got = models.StreamSimple(t.Context(), model, req).Result()
			} else {
				got = models.CompleteSimple(t.Context(), model, req)
			}
			// When a fresh client resumes from serialized history after a tool error.
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := ai.DecodeMessage(raw)
			if err != nil {
				t.Fatal(err)
			}
			req.Messages = append(req.Messages, saved, ai.ToolResultMessage{ToolCallID: "tool_1", ToolName: "read", IsError: true, Content: ai.UserContentBlocks{ai.TextContent{Text: "failed-read"}}})
			models = relayModels(t, ai.APIAnthropicMessages, srv.URL)
			model = models.GetModel("local", "test")
			var next *ai.AssistantMessage
			if stream {
				next = models.StreamSimple(t.Context(), model, req).Result()
			} else {
				next = models.CompleteSimple(t.Context(), model, req)
			}
			// Then the server sees the signed block and can continue.
			if next.StopReason != ai.StopReasonStop || len(next.Content) != 1 || next.Content[0] != (ai.TextContent{Text: "retry"}) {
				t.Fatalf("first=%s next=%+v", raw, next)
			}
		})
	}
}

func TestUserClaudeContinuesAfterSignedAnswer(t *testing.T) {
	t.Parallel()
	// Given an earlier signed answer and a subsequent user turn.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"signature":"opaque"`) || !strings.Contains(string(raw), `"thinking":"prior"`) {
			t.Errorf("missing signed history: %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()
	models := relayModels(t, ai.APIAnthropicMessages, srv.URL)
	// When the next turn has no tool reference for the earlier block.
	got := models.CompleteSimple(t.Context(), models.GetModel("local", "test"), ai.Context{Messages: []ai.Message{
		ai.UserMessage{Content: ai.UserText("start")},
		ai.AssistantMessage{Provider: "local", API: ai.APIAnthropicMessages, Model: "test", Content: []ai.AssistantContentBlock{ai.ThinkingContent{Thinking: "prior", ThinkingSignature: "opaque"}, ai.TextContent{Text: "answer"}}},
		ai.UserMessage{Content: ai.UserText("next")}}})
	// Then the answer can continue without fabricating a tool call.
	if got.StopReason != ai.StopReasonStop {
		t.Fatalf("next turn: %+v", got)
	}
}

func TestUserClaudeRejectsReorderedThinking(t *testing.T) {
	t.Parallel()
	// Given a signed block after a tool, the intermediate response would move it to the front.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"a","name":"read","input":{}},{"type":"thinking","thinking":"after a","signature":"opaque"},{"type":"tool_use","id":"b","name":"read","input":{}}],"stop_reason":"tool_use"}`)
	}))
	defer srv.Close()
	models := relayModels(t, ai.APIAnthropicMessages, srv.URL)
	// When the provider returns a sequence that cannot survive conversion.
	got := models.CompleteSimple(t.Context(), models.GetModel("local", "test"), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}})
	// Then no calls from that response are available for execution.
	if got.StopReason != ai.StopReasonError || !strings.Contains(got.ErrorMessage, "unsupported signed thinking layout") || len(got.Content) != 0 {
		t.Fatalf("converted response: %+v", got)
	}
}

func TestUserOpenCodeGoCompletionHeaders(t *testing.T) {
	t.Parallel()
	// Given the three wire formats used by the built-in gateway.
	for _, id := range []string{"deepseek-v4.1-flash", "gpt-5.4", "claude-sonnet-4"} {
		t.Run(id, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if values := r.Header.Values("x-opencode-session"); len(values) != 1 || values[0] != "stale" {
					t.Errorf("unexpected session headers %q", values)
				}
				if r.Header.Get("X-Trace") != "trace" || r.Header.Get("Accept") != "application/json" {
					t.Error("missing completion headers")
				}
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer server.Close()
			model := ai.LegacyProviderModel("opencode-go", server.URL+"/anthropic", ai.APIAnthropicMessages, id)
			model.ProviderMeta.Headers = map[string]string{"X-Opencode-Session": "model"}
			models := ai.CreateModels()
			defer models.Close()
			models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{ID: "custom", API: ai.StreamProvider, Models: []*ai.Model{model}}))
			// When a non-streaming completion has a conflicting request header.
			headers := map[string]string{"X-OpenCode-Session": "stale", "X-Trace": "trace"}
			got := models.CompleteSimple(t.Context(), models.GetModel("custom", id), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("summary")}}}, ai.StreamOptions{SessionID: "conversation", Headers: headers})
			// Then the explicit request header wins only on the outgoing HTTP request.
			if got.FailureResponse == nil || got.FailureResponse.Status != http.StatusBadRequest || headers["X-OpenCode-Session"] != "stale" || model.ProviderMeta.Headers["X-Opencode-Session"] != "model" {
				t.Fatalf("unexpected result or mutated headers: %s", got.ErrorMessage)
			}
		})
	}
}

func TestUserControlsOpenCodeSessionHeader(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"opencode", "opencode-go"} {
		root := "https://opencode.ai/inference/"
		if directory == "opencode-go" {
			root += "go/"
		}
		official := root + "openai/v1"
		for _, tc := range []struct {
			base, mode string
			headers    map[string]string
			want       string
		}{
			{official, ai.APIAuto, nil, "conversation"},
			{root + "anthropic/v1", ai.APIExplicit, nil, "conversation"},
			{root + "anthropic", ai.APIExplicit, nil, "conversation"},
			{root + "custom", ai.APIExplicit, nil, ""},
			{"https://custom.invalid/v1", ai.APIAuto, nil, ""},
			{root + "custom", ai.APIAuto, nil, ""},
			{"https://opencode.ai.invalid/inference/go/openai/v1", ai.APIExplicit, nil, ""},
			{official, ai.APIExplicit, map[string]string{"x-OPENCODE-session": ""}, ""},
			{official, ai.APIExplicit, map[string]string{"x-OPENCODE-session": "override"}, "override"},
			{official, ai.APIExplicit, nil, "conversation"},
		} {
			var c *ai.Catalog
			id, api, path := "gpt-5.6-luna", ai.APIOpenAICompletions, "/chat/completions"
			if tc.mode == ai.APIAuto {
				path = "/responses"
			} else if strings.HasPrefix(tc.base, root+"anthropic") {
				id, api, path = "claude-haiku-5-5", ai.APIAnthropicMessages, "/messages"
			}
			m, _ := c.ResolveModel(id, ai.ModelOptions{DirectoryID: directory, ProviderID: "custom", BaseURL: tc.base, API: api, APIMode: tc.mode})
			models := ai.CreateModels()
			models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{ID: "custom", API: ai.StreamProvider, Models: []*ai.Model{m}}))
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != tc.base+path || r.Header.Get("x-opencode-session") != tc.want || tc.want == "" && len(r.Header.Values("x-opencode-session")) != 0 {
					t.Errorf("wrong destination or session header at %s", r.URL)
				}
				return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://other.invalid/"}}, Body: http.NoBody}, nil
			})}
			got := models.CompleteSimple(t.Context(), models.GetModel("custom", m.ID), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("local")}}}, ai.StreamOptions{Fetch: client, SessionID: "conversation", Headers: tc.headers})
			models.Close()
			if got.FailureResponse == nil || got.FailureResponse.Status != http.StatusTemporaryRedirect {
				t.Errorf("expected blocked redirect: %s", got.ErrorMessage)
			}
		}
	}
}

func TestUserContinuesAfterSwitchingSignedModel(t *testing.T) {
	t.Parallel()
	// Given a signed response followed by a tool result.
	for _, tc := range []struct {
		name, provider, id string
		source, target     ai.API
	}{
		{"google-claude", "local", "test", ai.APIGoogleGenerativeAI, ai.APIAnthropicMessages},
		{"google-chat", "local", "test", ai.APIGoogleGenerativeAI, ai.APIOpenAICompletions},
		{"google-responses", "local", "test", ai.APIGoogleGenerativeAI, ai.APIOpenAIResponses},
		{"other-instance", "other", "test", ai.APIAnthropicMessages, ai.APIAnthropicMessages},
		{"other-model", "local", "old", ai.APIAnthropicMessages, ai.APIAnthropicMessages},
		{"unknown-source", "", "", "", ai.APIAnthropicMessages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := ai.AssistantMessage{Provider: tc.provider, Model: tc.id, API: tc.source, Content: []ai.AssistantContentBlock{
				ai.ThinkingContent{Thinking: "private-plan", ThinkingSignature: "YWJj"},
				ai.TextContent{Text: "visible-answer", TextSignature: "ZGVm"},
				ai.ToolCall{ID: "call_a", Name: "lookup", Arguments: ai.JSONObject{"key": "value"}, ThoughtSignature: "Z2hp"},
			}}
			// When a different account, API or model continues the conversation.
			models := relayModels(t, tc.target, "https://local.invalid/v1")
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				// Then the answer, tool and result survive without foreign reasoning or signatures.
				for _, secret := range []string{"private-plan", "YWJj", "ZGVm", "Z2hp"} {
					if strings.Contains(string(raw), secret) {
						t.Error("foreign thinking or signature in request")
					}
				}
				for _, part := range []string{"visible-answer", "lookup", "call_a", "found-item"} {
					if !strings.Contains(string(raw), part) {
						t.Errorf("missing %s", part)
					}
				}
				return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
			})}
			result := models.CompleteSimple(t.Context(), models.GetModel("local", "test"), ai.Context{Messages: []ai.Message{
				ai.UserMessage{Content: ai.UserText("go")}, prior, ai.ToolResultMessage{ToolCallID: "call_a", ToolName: "lookup", Content: ai.UserContentBlocks{ai.TextContent{Text: "found-item"}}},
			}}, ai.StreamOptions{Fetch: client})
			if result.FailureResponse == nil {
				t.Fatalf("request blocked: %s", result.ErrorMessage)
			}
		})
	}
}
