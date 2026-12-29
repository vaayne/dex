package ai_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func completionTransport(payload string, observe func(*http.Request, ai.JSONObject)) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body ai.JSONObject
		if err := json.UnmarshalRead(r.Body, &body); err != nil {
			return nil, err
		}
		observe(r, body)
		format := "text/event-stream"
		if strings.HasPrefix(payload, "{") {
			format = "application/json"
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {format}}, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
}

const completionStop = `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}

`

func TestUserRequiresStrictCompletionsTools(t *testing.T) {
	t.Parallel()
	// Given a supported strict declaration followed by an incompatible one.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "custom", DirectoryID: "deepseek", BaseURL: "https://local.invalid", API: ai.APIOpenAICompletions, APIMode: ai.APIAuto, Models: []string{"deepseek-flash"}, APIKey: "synthetic"}))
	for _, choice := range []string{"auto", "none", "any"} {
		t.Run(choice, func(t *testing.T) {
			t.Parallel()
			policy := ai.ConstrainedSampling{Type: "json_schema", Strict: "require"}
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}, Tools: []ai.ToolSchema{
				{Name: "first", Parameters: ai.JSONObject{"type": "object"}, ConstrainedSampling: policy},
				{Name: "second", Parameters: ai.JSONObject{"type": "object", "additionalProperties": true}, ConstrainedSampling: policy},
			}}
			// When a caller selects a tool policy, even one that disables calls.
			client := completionTransport(completionStop, func(*http.Request, ai.JSONObject) { t.Error("invalid tool reached transport") })
			got := reg.StreamSimple(t.Context(), reg.GetModel("custom", "deepseek-flash"), input, ai.StreamOptions{Fetch: client, ToolChoice: choice}).Result()
			// Then all declarations must pass before dispatch.
			if got.StopReason != ai.StopReasonError || !strings.Contains(got.ErrorMessage, "second") || !strings.Contains(got.ErrorMessage, "additionalProperties") {
				t.Fatalf("expected second tool rejection, got %s %s", got.StopReason, got.ErrorMessage)
			}
		})
	}
}

func TestUserControlsCompletionsDefaults(t *testing.T) {
	t.Parallel()
	// Given an account whose directory identity differs from its instance name.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.ProviderMeta.DirectoryID = "deepseek"
	m.Capabilities.MaxOutputTokens = 512
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
	client := completionTransport(completionStop, func(r *http.Request, body ai.JSONObject) {
		if body["temperature"] != 0.0 || body["tool_choice"] != "none" || body["max_tokens"] != 512.0 || body["max_completion_tokens"] != nil {
			t.Errorf("unexpected options: %v", body)
		}
		for _, h := range []string{"x-opencode-session", "x-session-id", "x-session-affinity", "session_id", "x-client-request-id"} {
			if r.Header.Get(h) != "" {
				t.Errorf("unexpected session header %s", h)
			}
		}
	})
	// When the user requests explicit zero temperature and no tool calls.
	got := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client, SessionID: "offline", Temperature: new(0.0), ToolChoice: "none"}).Result()
	// Then the configured output limit uses the provider's field.
	if got.StopReason != ai.StopReasonStop {
		t.Fatal(got.ErrorMessage)
	}
}

func TestUserReceivesCompletionsCacheUsage(t *testing.T) {
	t.Parallel()
	// Given the same usage either beside the last token or in a trailing event.
	for _, tc := range []struct {
		name, fields string
		inline       bool
		read, write  int
	}{
		{"nested", `"prompt_tokens_details":{"cached_tokens":5,"cache_write_tokens":3},"cached_tokens":8,"prompt_cache_hit_tokens":7`, false, 5, 3},
		{"inline", `"prompt_tokens_details":{"cached_tokens":5}`, true, 5, 0},
		{"explicit zero", `"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":5`, false, 0, 0},
		{"hit zero", `"prompt_cache_hit_tokens":0,"cached_tokens":9,"prompt_tokens_details":{"cache_write_tokens":3}`, false, 0, 3},
		{"hit", `"prompt_cache_hit_tokens":4,"cached_tokens":9`, false, 4, 0},
		{"top", `"cached_tokens":3`, false, 3, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := relayModels(t, ai.APIOpenAICompletions, "https://local.invalid")
			usage := fmt.Sprintf(`"usage":{"prompt_tokens":22,"completion_tokens":7,"total_tokens":29,"completion_tokens_details":{"reasoning_tokens":2},%s}`, tc.fields)
			wire := completionStop + "data: {\"choices\":[]," + usage + "}\n\n"
			if tc.inline {
				wire = strings.TrimSuffix(completionStop, "}\n\n") + "," + usage + "}\n\n"
			}
			// When a provider returns either an event stream or a JSON reply.
			for _, format := range []string{"text/event-stream", "application/json"} {
				payload := wire + "data: [DONE]\n\n"
				if format == "application/json" {
					payload = `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` + usage + "}"
				}
				client := completionTransport(payload, func(*http.Request, ai.JSONObject) {})
				got := reg.StreamSimple(t.Context(), reg.GetModel("local", "test"), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}, ai.StreamOptions{Fetch: client}).Result()
				// Then cached reads and writes are excluded from input exactly once.
				u := got.Usage
				if got.StopReason != ai.StopReasonStop || u.CacheRead != tc.read || u.CacheWrite != tc.write || u.Input != 22-tc.read-tc.write || u.Output != 7 || u.TotalTokens != 29 || u.Reasoning == nil || *u.Reasoning != 2 {
					t.Errorf("%s %s usage %+v", format, got.ErrorMessage, u)
				}
			}
		})
	}
}

func TestUserOverridesCompletionsTools(t *testing.T) {
	t.Parallel()
	// Given a custom endpoint with strict support explicitly enabled.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.Capabilities.Completions.SupportsStrictMode = new(true)
	shared := ai.JSONObject{"type": "object", "properties": ai.JSONObject{"note": ai.JSONObject{"type": "string", "const": "x"}}}
	fallback := ai.JSONObject{"type": "object", "additionalProperties": true}
	policy := ai.ConstrainedSampling{Type: "json_schema", Strict: "prefer"}
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}, Tools: []ai.ToolSchema{
		{Name: "strict", Parameters: shared, ConstrainedSampling: policy},
		{Name: "plain", Parameters: shared},
		{Name: "fallback", Parameters: fallback, ConstrainedSampling: policy},
	}}
	var want []ai.JSONObject
	if err := json.Unmarshal([]byte(`[
 {"type":"function","function":{"name":"strict","strict":true,"parameters":{"type":"object","required":["note"],"additionalProperties":false,"properties":{"note":{"anyOf":[{"type":"string","const":"x"},{"type":"null"}]}}}}},
 {"type":"function","function":{"name":"plain","strict":false,"parameters":{"type":"object","properties":{"note":{"type":"string","const":"x"}}}}},
 {"type":"function","function":{"name":"fallback","strict":false,"parameters":{"type":"object","additionalProperties":true}}}
 ]`), &want); err != nil {
		t.Fatal(err)
	}
	// When a single request mixes preferred and ordinary declarations.
	client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
		tools, ok := body["tools"].([]any)
		if !ok || len(tools) != len(want) {
			t.Errorf("missing declarations: %v", body)
			return
		}
		for i, tool := range tools {
			if !reflect.DeepEqual(tool, want[i]) {
				t.Errorf("tool %d: %v, want %v", i, tool, want[i])
			}
		}
	})
	got := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client}).Result()
	// Then only compatible preferred declarations change, without mutating the caller.
	if got.StopReason != ai.StopReasonStop || shared["required"] != nil {
		t.Fatalf("%s, schema %v", got.ErrorMessage, shared)
	}
}

func TestUserControlsNativeCompletions(t *testing.T) {
	t.Parallel()
	// Given a directory default overridden by per-model compatibility and sampling parameters.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.ProviderMeta.DirectoryID = "deepseek"
	m.ProviderMeta.Reasoning = true
	m.Capabilities.ContextWindow = 8192
	m.Capabilities.MaxOutputTokens = 8000
	m.Capabilities.Completions = ai.CompletionsCompat{MaxTokensField: "max_completion_tokens", SupportsStrictMode: new(false)}
	m.SamplingParams = ai.JSONObject{"temperature": 0.7, "top_p": 0.6}
	m.SamplingParamsByThinkingLevel = map[ai.ModelThinkingLevel]ai.JSONObject{"high": {"temperature": 0.3, "top_p": 0.5}}
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}}
	for _, tc := range []struct {
		name   string
		native bool
		limit  *int
		want   any
	}{
		{"native omitted", true, nil, nil}, {"native zero", true, new(0), nil}, {"native unbounded", true, new(8000), 8000.0},
		{"simple default", false, nil, 4094.0}, {"simple zero", false, new(0), nil}, {"simple explicit", false, new(73), 73.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// When explicit sampling overrides the named temperature and model defaults.
			o := ai.StreamOptions{Temperature: new(0.9), Thinking: "high", SamplingParams: ai.JSONObject{"temperature": 0}, ToolChoice: "required"}
			if tc.limit != nil {
				o.MaxTokensSet = true
				o.MaxTokens = *tc.limit
			}
			o.Fetch = completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
				_, legacy := body["max_tokens"]
				_, set := body["max_completion_tokens"]
				if legacy || set != (tc.want != nil) || body["max_completion_tokens"] != tc.want || body["temperature"] != 0.0 || body["top_p"] != 0.5 || body["tool_choice"] != "required" {
					t.Errorf("unexpected options %v", body)
				}
			})
			var stream *ai.AssistantMessageEventStream
			if tc.native {
				stream = reg.StreamCompletions(t.Context(), m, input, o)
			} else {
				stream = reg.StreamSimple(t.Context(), m, input, o)
			}
			// Then only the simplified request derives and caps the output limit.
			if got := stream.Result(); got.StopReason != ai.StopReasonStop {
				t.Fatal(got.ErrorMessage)
			}
		})
	}
}

func TestUserSelectsCompletionsFunction(t *testing.T) {
	t.Parallel()
	// Given a directory that normally supports strict schemas and a model that opts out.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.ProviderMeta.DirectoryID = "openrouter"
	m.Capabilities.Completions.SupportsStrictMode = new(false)
	choice := ai.JSONObject{"type": "function", "function": ai.JSONObject{"name": "lookup"}}
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}, Tools: []ai.ToolSchema{{Name: "lookup", Parameters: ai.JSONObject{"type": "object"}, ConstrainedSampling: ai.ConstrainedSampling{Type: "json_schema", Strict: "prefer"}}}}
	// When the native caller selects a specific function.
	o := ai.StreamOptions{ToolChoiceObject: choice, Fetch: completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
		want := []any{ai.JSONObject{"type": "function", "function": ai.JSONObject{"name": "lookup", "parameters": ai.JSONObject{"type": "object"}}}}
		if !reflect.DeepEqual(body["tool_choice"], choice) || !reflect.DeepEqual(body["tools"], want) {
			t.Errorf("unexpected function selection %v", body)
		}
	})}
	got := reg.StreamCompletions(t.Context(), m, input, o).Result()
	// Then the selection survives and the declaration omits strict entirely.
	if got.StopReason != ai.StopReasonStop {
		t.Fatal(got.ErrorMessage)
	}
}

func TestUserRefreshesCompletionsLimits(t *testing.T) {
	t.Parallel()
	// Given a fresh directory that reports identical limits for unrelated models.
	const raw = `{"other":{"npm":"@ai-sdk/openai-compatible","api":"https://local.invalid","models":{"deepseek-flash":{"limit":{"context":1048576,"output":393216}}}}, "openrouter":{"npm":"@openrouter/ai-sdk-provider","api":"https://local.invalid/v1","models":{
 "moonshotai/kimi-k3.1-pro:tee":{"limit":{"context":1048576,"output":8192}},
 "moonshotai/kimi-k30":{"limit":{"context":1048576,"output":8192}},
 "~moonshotai/kimi-latest":{"limit":{"context":1048576,"output":8192}},
 "moonshotai/kimi-k2.5":{"limit":{"context":1048576,"output":8192}},
 "nvidia/nemotron-3.5-super-vl":{"limit":{"context":1048576,"output":8192}}}},
 "deepseek":{"npm":"@ai-sdk/openai-compatible","api":"https://local.invalid","models":{"deepseek-flash":{"limit":{"context":1048576,"output":393216}}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, raw) }))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "catalog.json")
	c := ai.NewCatalog(ai.CatalogOptions{SourceURL: srv.URL, CachePath: path})
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("missing catalog")
	}
	// When a caller reopens the saved catalog and selects the model.
	c = ai.NewCatalog(ai.CatalogOptions{SourceURL: srv.URL, CachePath: path, Offline: true})
	for _, tc := range []struct {
		dir, id string
		want    int
	}{
		{"deepseek", "deepseek-flash", 384000},
		{"other", "deepseek-flash", 393216},
		{"openrouter", "moonshotai/kimi-k3.1-pro:tee", 131072},
		{"openrouter", "~moonshotai/kimi-latest", 131072},
		{"openrouter", "moonshotai/kimi-k2.5", 4096},
		{"openrouter", "moonshotai/kimi-k30", 8192},
		{"openrouter", "nvidia/nemotron-3.5-super-vl", 8192},
	} {
		// Then only fixed provider rules supersede directory defaults.
		m, ok := c.Model(tc.dir, tc.id)
		if !ok {
			t.Fatalf("missing %s/%s", tc.dir, tc.id)
		}
		if m.Capabilities.MaxOutputTokens != tc.want {
			t.Errorf("%s/%s: got %d, want %d", tc.dir, tc.id, m.Capabilities.MaxOutputTokens, tc.want)
		}
	}
	opts := ai.ModelOptions{ProviderID: "account", DirectoryID: "deepseek", API: ai.APIOpenAIResponses, APIMode: ai.APIExplicit}
	m, _ := c.ResolveModel("deepseek-flash", opts)
	if m.Capabilities.MaxOutputTokens != 393216 {
		t.Error("completions rule applied to responses")
	}
	opts.API = ai.APIOpenAICompletions
	opts.Upstream = &ai.UpstreamModel{MaxOutputTokens: new(393216)}
	m, _ = c.ResolveModel("deepseek-flash", opts)
	if m.Capabilities.MaxOutputTokens != 393216 {
		t.Error("lost explicit discovery limit")
	}
	opts.Override = &ai.ModelConfig{MaxOutputTokens: 400000, ContextWindow: 1048576}
	m, _ = c.ResolveModel("deepseek-flash", opts)
	if m.Capabilities.MaxOutputTokens != 400000 {
		t.Error("lost user limit")
	}
}

func TestUserRequiresStrictToolsOnManualCompletions(t *testing.T) {
	t.Parallel()
	// Given an unbound instance that shares a built-in name and URL.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	defer reg.Close()
	reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "deepseek", API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://api.deepseek.com", Models: []string{"deepseek-flash"}, APIKey: "synthetic"}))
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}, Tools: []ai.ToolSchema{{Name: "lookup", Parameters: ai.JSONObject{"type": "object"}, ConstrainedSampling: ai.ConstrainedSampling{Type: "json_schema", Strict: "require"}}}}
	// When a tool needs strict support without an explicit capability.
	client := completionTransport(completionStop, func(*http.Request, ai.JSONObject) { t.Error("unexpected request") })
	got := reg.StreamSimple(t.Context(), reg.GetModel("deepseek", "deepseek-flash"), input, ai.StreamOptions{Fetch: client}).Result()
	// Then neither the account name nor the endpoint authorizes strict tools.
	if got.StopReason != ai.StopReasonError || !strings.Contains(got.ErrorMessage, "strict tools are unsupported") {
		t.Fatalf("got %s %s", got.StopReason, got.ErrorMessage)
	}
}

func TestUserResumesCompletionsThinking(t *testing.T) {
	t.Parallel()
	// Given a proxy that sends both field aliases, then a tool call.
	const stream = `data: {"choices":[{"index":0,"delta":{"reasoning":"duplicate","reasoning_content":"think","content":"visible"}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","id":"c","function":{"name":"find","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}

`
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
	first := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: completionTransport(stream, func(*http.Request, ai.JSONObject) {})}).Result()
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := ai.DecodeMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	// When a caller resumes the saved turn on the same instance or another one.
	input.Messages = append(input.Messages, saved, ai.ToolResultMessage{ToolCallID: "c", ToolName: "find", Content: ai.UserContentBlocks{ai.TextContent{Text: "found"}}})
	for _, foreign := range []bool{false, true} {
		a := saved.(ai.AssistantMessage)
		if foreign {
			a.Provider = "other"
		}
		input.Messages[1] = a
		client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
			// Then only the original instance receives the thought. Both keep the answer and tool pair.
			messages := body["messages"].([]any)
			assistant := messages[1].(ai.JSONObject)
			var want any = "think"
			if foreign {
				want = nil
			}
			if assistant["reasoning_content"] != want || assistant["reasoning"] != nil || assistant["content"] != "visible" ||
				assistant["tool_calls"].([]any)[0].(ai.JSONObject)["id"] != "c" || messages[2].(ai.JSONObject)["tool_call_id"] != "c" {
				t.Errorf("foreign=%t: %v", foreign, messages)
			}
		})
		if got := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client}).Result(); got.StopReason != ai.StopReasonStop {
			t.Fatal(got.ErrorMessage)
		}
	}
}

func TestUserUpdatesCompletionsTools(t *testing.T) {
	t.Parallel()
	// Given K3 history with a removed tool, its replacement and a new tool.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "custom", DirectoryID: "moonshotai", BaseURL: "https://custom.invalid", API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, Models: []string{"kimi-k3"}, APIKey: "synthetic"}))
	input := ai.Context{Messages: []ai.Message{
		ai.SystemMessage{Content: "rules", ToolsAdded: []ai.ToolSchema{{Name: "find"}}},
		ai.UserMessage{Content: ai.UserText("go")},
		ai.SystemMessage{ToolsRemoved: []ai.ToolReference{{Name: "find"}}},
		ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "find", Description: "replacement"}}},
		ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "extra"}}, Content: "update"},
		ai.UserMessage{Content: ai.UserText("more")},
	}}
	// When a caller submits the current history.
	client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
		// Then only the replacement belongs at the top. Later additions precede the text update.
		tools := body["tools"].([]any)
		msgs := body["messages"].([]any)
		if len(tools) != 1 || tools[0].(ai.JSONObject)["function"].(ai.JSONObject)["description"] != "replacement" || len(msgs) != 5 ||
			msgs[2].(ai.JSONObject)["tools"].([]any)[0].(ai.JSONObject)["function"].(ai.JSONObject)["name"] != "extra" || msgs[3].(ai.JSONObject)["content"] != "update" {
			t.Errorf("request: %v", body)
		}
	})
	if got := reg.StreamSimple(t.Context(), reg.GetModel("custom", "kimi-k3"), input, ai.StreamOptions{Fetch: client}).Result(); got.StopReason != ai.StopReasonStop {
		t.Fatal(got.ErrorMessage)
	}
}

func TestUserCachesCompletionsPrefix(t *testing.T) {
	t.Parallel()
	// Given a custom OpenRouter instance and a batch model.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	const id = "anthropic/claude-fable-5:batch"
	reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "custom", DirectoryID: "openrouter", BaseURL: "https://custom.invalid", API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, Models: []string{id}, APIKey: "synthetic"}))
	input := ai.Context{SystemPrompt: "rules", Tools: []ai.ToolSchema{{Name: "find"}}, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
	// When the caller requests long retention on a custom address.
	client := completionTransport(completionStop, func(r *http.Request, body ai.JSONObject) {
		// Then the request marks all three boundaries without sending session identity.
		raw, err := json.Marshal(body, json.Deterministic(true))
		if err != nil || strings.Count(string(raw), `"cache_control":{"ttl":"1h","type":"ephemeral"}`) != 3 || body["prompt_cache_retention"] != "24h" || strings.Contains(fmt.Sprint(r.Header), "private-session") {
			t.Errorf("cache request: %s (%v)", raw, err)
		}
	})
	if got := reg.StreamSimple(t.Context(), reg.GetModel("custom", id), input, ai.StreamOptions{Fetch: client, SessionID: "private-session", Env: map[string]string{"PI_CACHE_RETENTION": "long"}}).Result(); got.StopReason != ai.StopReasonStop {
		t.Fatal(got.ErrorMessage)
	}
}

func TestUserFinishesCompletionsToolsBeforeUpdates(t *testing.T) {
	t.Parallel()
	// Given a system update between three calls and two out-of-order results.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.Capabilities.Completions.SupportsMidConvoSystemMessages = new(true)
	m.Capabilities.Completions.SupportsMidConvoToolAdditions = new(true)
	call := func(id string) ai.ToolCall { return ai.ToolCall{ID: id, Name: "find", Arguments: ai.JSONObject{}} }
	result := func(id string) ai.ToolResultMessage {
		return ai.ToolResultMessage{ToolCallID: id, ToolName: "find", Content: ai.UserContentBlocks{ai.TextContent{Text: "real"}}}
	}
	input := ai.Context{Messages: []ai.Message{
		ai.SystemMessage{Content: "rules", ToolsAdded: []ai.ToolSchema{{Name: "find"}}},
		ai.AssistantMessage{StopReason: ai.StopReasonError, Content: []ai.AssistantContentBlock{call("bad")}},
		ai.AssistantMessage{StopReason: ai.StopReasonToolUse, Content: []ai.AssistantContentBlock{call("a"), call("b"), call("c")}},
		ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "extra"}}, Content: "update"},
		result("c"), result("a"),
	}}
	// When the next request ends here or begins another turn.
	for _, next := range []ai.Message{nil, ai.UserMessage{Content: ai.UserText("go")}, ai.AssistantMessage{StopReason: ai.StopReasonAborted, Content: []ai.AssistantContentBlock{call("bad")}}} {
		history := input
		if next != nil {
			history.Messages = append(history.Messages, next)
		}
		client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
			// Then real results stay in order and the missing result precedes the update.
			var sequence []string
			for _, row := range body["messages"].([]any) {
				msg := row.(ai.JSONObject)
				switch msg["role"] {
				case "tool":
					sequence = append(sequence, fmt.Sprint(msg["tool_call_id"], "=", msg["content"]))
				case "system":
					if msg["tools"] != nil {
						sequence = append(sequence, "tools")
					} else {
						sequence = append(sequence, fmt.Sprint(msg["content"]))
					}
				default:
					sequence = append(sequence, fmt.Sprint(msg["role"]))
				}
			}
			want := []string{"rules", "assistant", "c=real", "a=real", "b=No result provided", "tools", "update"}
			if _, ok := next.(ai.UserMessage); ok {
				want = append(want, "user")
			}
			if !reflect.DeepEqual(sequence, want) {
				t.Errorf("sequence = %v, want %v", sequence, want)
			}
		})
		if got := reg.StreamSimple(t.Context(), m, history, ai.StreamOptions{Fetch: client}).Result(); got.StopReason != ai.StopReasonStop {
			t.Fatal(got.ErrorMessage)
		}
	}
}

func TestUserImportsCompletionsCallIDs(t *testing.T) {
	t.Parallel()
	// Given two long IDs that differ only after OpenAI's limit, plus Responses item IDs.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	prefix := strings.Repeat("x", 40)
	plain := []string{prefix + "a", prefix + "b"}
	compound := []string{prefix + "xx|item_1", prefix + "xx|item_2", "call_1|item_1"}
	converted := []string{prefix[:31] + "_ydriql19", prefix[:31] + "_1h96giwd", "call_1_item_1"}
	for _, tc := range []struct {
		name, instance, directory string
		source                    ai.API
		wantPlain, wantCompound   []string
	}{
		{"custom", "local", "", ai.APIOpenAIResponses, plain, converted},
		{"same name", "openai", "", ai.APIOpenAIResponses, plain, converted},
		{"bound alias", "work", "openai", ai.APIOpenAIResponses, []string{prefix, prefix}, converted},
		{"same model", "work", "openai", ai.APIOpenAICompletions, plain, compound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := ai.CreateModels()
			t.Cleanup(reg.Close)
			reg.SetProvider(c.Provider(ai.ProviderConfig{
				ID: tc.instance, DirectoryID: tc.directory, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit,
				BaseURL: "https://custom.invalid", APIKey: "synthetic", Models: []string{"test"},
			}))
			a := ai.AssistantMessage{API: tc.source, Provider: tc.instance, Model: "test", StopReason: ai.StopReasonToolUse}
			ids := slices.Concat(plain, compound)
			for _, id := range ids {
				a.Content = append(a.Content, ai.ToolCall{ID: id, Name: "find", Arguments: ai.JSONObject{}})
			}
			input := ai.Context{Messages: []ai.Message{a}}
			for _, id := range slices.Backward(ids) {
				input.Messages = append(input.Messages, ai.ToolResultMessage{ToolCallID: id, ToolName: "find", Content: ai.UserContentBlocks{ai.TextContent{Text: "result " + id}}})
			}
			// When the same history is sent with results in reverse order.
			client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
				// Then only the bound OpenAI provider truncates imported plain IDs.
				msgs := body["messages"].([]any)
				calls := msgs[0].(ai.JSONObject)["tool_calls"].([]any)
				want := slices.Concat(tc.wantPlain, tc.wantCompound)
				if len(calls) != len(want) || len(msgs) != 1+len(want) {
					t.Errorf("messages: %v", msgs)
					return
				}
				for i, id := range want {
					call := calls[i].(ai.JSONObject)
					result := msgs[len(want)-i].(ai.JSONObject)
					if call["id"] != id || result["tool_call_id"] != id || result["content"] != "result "+ids[i] {
						t.Errorf("pair %d: want %q, got %v and %v", i, id, call, result)
					}
				}
			})
			if got := reg.StreamSimple(t.Context(), reg.GetModel(tc.instance, "test"), input, ai.StreamOptions{Fetch: client}).Result(); got.StopReason != ai.StopReasonStop {
				t.Fatal(got.ErrorMessage)
			}
		})
	}
}

func TestUserNamesManualCompletionsInstanceOpenRouter(t *testing.T) {
	t.Parallel()
	// Given an unrelated endpoint with the same name as a catalog provider.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	const id = "anthropic/claude-fable-5:batch"
	reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "openrouter", BaseURL: "https://custom.invalid", API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, Models: []string{id}, APIKey: "synthetic"}))
	m := reg.GetModel("openrouter", id)
	input := ai.Context{SystemPrompt: "rules", Tools: []ai.ToolSchema{{Name: "find", Parameters: ai.JSONObject{"type": "object"}}}, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
	// When a caller sends an ordinary tool with default or explicit cache settings.
	for _, format := range []string{"", "anthropic", "none"} {
		m.Capabilities.Completions.CacheControlFormat = format
		client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
			// Then only the explicit format marks the tool, without a session key.
			marked := body["tools"].([]any)[0].(ai.JSONObject)["cache_control"] != nil
			if marked != (format == "anthropic") || body["prompt_cache_key"] != nil {
				t.Errorf("format %q: %v", format, body)
			}
		})
		if got := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client, SessionID: "private-session"}).Result(); got.StopReason != ai.StopReasonStop {
			t.Fatal(got.ErrorMessage)
		}
	}
}
