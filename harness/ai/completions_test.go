package ai_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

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

func TestUserSeparatesCompletionsProviderDefaults(t *testing.T) {
	t.Parallel()
	// Given several accounts for the same model, including names that match catalog providers.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	const model = "deepseek-flash"
	const custom = "https://custom.invalid"
	type fields struct{ reasoning, retention, maxTokens, maxCompletionTokens any }
	standard := fields{retention: "24h", maxCompletionTokens: 777.0}
	deepseek := fields{reasoning: "", retention: "24h", maxTokens: 777.0}
	short := fields{maxTokens: 777.0}
	enable := ai.CompletionsCompat{RequiresReasoningContentOnAssistantMessages: new(true), SupportsLongCacheRetention: new(true), MaxTokensField: "max_tokens"}
	disable := ai.CompletionsCompat{RequiresReasoningContentOnAssistantMessages: new(false), SupportsLongCacheRetention: new(false), MaxTokensField: "max_completion_tokens"}
	cases := []struct {
		id, directory, base string
		compat              ai.CompletionsCompat
		want                fields
	}{
		{"neutral", "", custom, ai.CompletionsCompat{}, standard},
		{"deepseek", "", custom, ai.CompletionsCompat{}, standard},
		{"together", "", custom, ai.CompletionsCompat{}, standard},
		{"primary", "deepseek", custom, ai.CompletionsCompat{}, deepseek},
		{"secondary", "together", custom, ai.CompletionsCompat{}, short},
		{"by-url", "", "https://api.deepseek.com", ai.CompletionsCompat{}, deepseek},
		{"short-url", "", "https://api.together.ai/v1", ai.CompletionsCompat{}, short},
		{"enabled", "together", custom, enable, deepseek},
		{"forced", "", custom, enable, deepseek},
		{"disabled", "deepseek", custom, disable, fields{maxCompletionTokens: 777.0}},
		{"baseten", "baseten", "", ai.CompletionsCompat{}, short},
	}
	for _, tc := range cases {
		if tc.base == "" {
			c.RegisterBuiltins(reg, map[string][]string{tc.id: {model}}, map[string]string{tc.id: "synthetic"}, func(string) (string, bool) { return "", false })
			continue
		}
		reg.SetProvider(c.Provider(ai.ProviderConfig{
			ID: tc.id, DirectoryID: tc.directory, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit,
			BaseURL: tc.base, APIKey: "synthetic", Models: []string{model},
			ModelConfigs: map[string]ai.ModelConfig{model: {Reasoning: true, ContextWindow: 32000, MaxOutputTokens: 4096, Input: []string{"text"}}},
		}))
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			// When each account resumes a visible answer and requests long retention.
			m := *reg.GetModel(tc.id, model)
			m.Capabilities.Completions = tc.compat
			input := ai.Context{Messages: []ai.Message{
				ai.AssistantMessage{Provider: tc.id, API: ai.APIOpenAICompletions, Model: model, StopReason: ai.StopReasonStop, Content: []ai.AssistantContentBlock{ai.TextContent{Text: "answer"}}},
				ai.UserMessage{Content: ai.UserText("go")},
			}}
			client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
				// Then provider rules follow the binding, while explicit settings take precedence.
				assistant := body["messages"].([]any)[0].(ai.JSONObject)
				got := fields{assistant["reasoning_content"], body["prompt_cache_retention"], body["max_tokens"], body["max_completion_tokens"]}
				if got != tc.want {
					t.Errorf("got %+v, want %+v: %v", got, tc.want, body)
				}
			})
			if got := reg.StreamSimple(t.Context(), &m, input, ai.StreamOptions{Fetch: client, CacheRetention: "long", MaxTokens: 777}).Result(); got.StopReason != ai.StopReasonStop {
				t.Fatal(got.ErrorMessage)
			}
		})
	}
}

func TestUserScopesCompletionsCacheKeys(t *testing.T) {
	t.Parallel()
	// Given a session longer than Pi's limit and two independently trusted routes.
	const router = "https://openrouter.ai/api/v1"
	const qwen = "https://token-plan.maas.qwencloudapi.com/compatible-mode/v1"
	const openai = "https://api.openai.com/v1"
	session := strings.Repeat("界🧪", 40)
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
	send := func(instance, service, base, mode string, o ai.StreamOptions) any {
		t.Helper()
		reg.SetProvider(c.Provider(ai.ProviderConfig{ID: instance, DirectoryID: service, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: base, APIKey: "synthetic", Models: []string{"test"}}))
		m := *reg.GetModel(instance, "test")
		m.Capabilities.Completions.PromptCacheKeyMode = mode
		var body ai.JSONObject
		o.Fetch = completionTransport(completionStop, func(r *http.Request, b ai.JSONObject) {
			body = b
			if r.Header.Get("X-Opencode-Session") != "" {
				t.Error("unexpected session header")
			}
		})
		if out := reg.StreamSimple(t.Context(), &m, input, o).Result(); out.StopReason != ai.StopReasonStop {
			t.Fatal(out.ErrorMessage)
		}
		return body["prompt_cache_key"]
	}
	// When only one part of the cache identity changes, the key must change.
	key := func(instance, service, base, id string) string {
		t.Helper()
		o := ai.StreamOptions{SessionID: id, CacheRetention: "long"}
		s, _ := send(instance, service, base, "", o).(string)
		if len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" || s != send(instance, service, base, "auto", o) {
			t.Fatal("invalid or unstable key")
		}
		return s
	}
	original := key("one", "openrouter", router, session)
	if original == key("two", "openrouter", router, session) {
		t.Error("shared key across instances")
	}
	if original == key("one", "openai", openai, session) {
		t.Error("shared key across services")
	}
	if original == key("one", "openrouter", router, session+"!") {
		t.Error("session suffix ignored")
	}
	if key("one:two", "openrouter", router, "three") == key("one", "openrouter", router, "two:three") {
		t.Error("ambiguous component boundaries")
	}
	// Then even enabled mode cannot extend trust to aliases or other paths.
	for _, tc := range []struct{ service, base string }{
		{"qwen-token-plan", qwen}, {"qwen-token-plan-individual", qwen}, {"deepseek", "https://api.deepseek.com"}, {"opencode-go", "https://opencode.ai/inference/openai/v1"},
		{"", openai}, {"openrouter", openai}, {"openai", "http://api.openai.com/v1"},
		{"openai", "https://api.openai.com.invalid/v1"}, {"openai", "https://api.openai.com@proxy.invalid/v1"},
		{"openai", openai + "/proxy"}, {"openai", openai + "?q=x"}, {"openai", openai + "/../v1"},
		{"openai", "https://api.openai.com:443/v1"},
	} {
		if send("openai", tc.service, tc.base, "enabled", ai.StreamOptions{SessionID: session, CacheRetention: "long"}) != nil {
			t.Errorf("unexpected key for %+v", tc)
		}
	}
	o := ai.StreamOptions{SessionID: session, Env: map[string]string{"PI_CACHE_RETENTION": "long"}}
	if send("one", "qwen-token-plan", qwen, "auto", o) != nil {
		t.Error("Qwen must not receive automatic cache keys")
	}
	if send("one", "openrouter", router, "", o) == nil {
		t.Error("missing environment default")
	}
	o.CacheRetention = "short"
	if send("one", "openrouter", router, "", o) != nil || send("one", "openrouter", router, "enabled", o) == nil {
		t.Error("short retention or explicit mode ignored")
	}
	if send("one", "openai", openai, "", o) == nil || send("one", "openai", openai, "disabled", o) != nil || send("one", "openai", openai, "enabled", ai.StreamOptions{}) != nil {
		t.Error("unexpected OpenAI default or opt-out")
	}
	if send("openai", "openai", openai, "", ai.StreamOptions{SessionID: "fixture"}) != "91a50c0e896e7f7b709ce6b69568be22c32a640d9fccf9257e50ccee9d769c41" {
		t.Error("cache key changed across versions")
	}
	o.SamplingParams = ai.JSONObject{"prompt_cache_key": "explicit"}
	if send("one", "openai", openai, "", o) != "explicit" {
		t.Error("request override lost")
	}
	o.CacheRetention = "none"
	o.SamplingParams = nil
	if send("one", "openai", openai, "enabled", o) != nil {
		t.Error("none must suppress automatic keys")
	}

	// A redirect must not forward the request body to a second destination.
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://proxy.invalid"}}, Body: http.NoBody}, nil
	})}
	out := reg.StreamSimple(t.Context(), reg.GetModel("one", "test"), input, ai.StreamOptions{SessionID: session, Fetch: client}).Result()
	if calls != 1 || out.StopReason != ai.StopReasonError {
		t.Fatalf("redirect: %d calls, stop %s", calls, out.StopReason)
	}
}

func TestUserReplaysCompletionsImages(t *testing.T) {
	t.Parallel()
	// Given a shared history with adjacent images and out-of-order results.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	a := ai.ImageContent{MimeType: "image/png", Data: "YQ=="}
	b := ai.ImageContent{MimeType: "image/png", Data: "Yg=="}
	call := func(id string) ai.ToolCall { return ai.ToolCall{ID: id, Name: "look", Arguments: ai.JSONObject{}} }
	input := ai.Context{Messages: []ai.Message{
		ai.UserMessage{Content: ai.UserContentBlocks{a, b}},
		ai.AssistantMessage{StopReason: ai.StopReasonToolUse, Content: []ai.AssistantContentBlock{call("1"), call("2"), call("3")}},
		ai.SystemMessage{Content: "update"},
		ai.ToolResultMessage{ToolCallID: "2", ToolName: "look", Content: ai.UserContentBlocks{b, a}},
		ai.ToolResultMessage{ToolCallID: "1", ToolName: "look"},
	}}
	snapshot := func() string {
		raw, err := json.Marshal(input.Messages, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	before := snapshot()
	// When the user changes the configured input modalities.
	for _, vision := range []bool{false, true} {
		modalities := []ai.ModelInputModality{ai.ModelInputText}
		if vision {
			modalities = append(modalities, ai.ModelInputImage)
		}
		reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "local", DirectoryID: "openrouter", API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://local.invalid", APIKey: "synthetic", Models: []string{"test"}, ModelConfigs: map[string]ai.ModelConfig{"test": {Input: modalities, ContextWindow: 8192, MaxOutputTokens: 1024}}}))
		m := reg.GetModel("local", "test")
		m.Capabilities.Completions.SupportsMidConvoSystemMessages = new(true)
		var rows []any
		client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) { rows = body["messages"].([]any) })
		if out := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client}).Result(); out.StopReason != ai.StopReasonStop {
			t.Fatal(out.ErrorMessage)
		}
		// Then image runs are replaced or attached after all results and before the update.
		if before != snapshot() {
			t.Fatal("history changed")
		}
		var got []string
		for _, row := range rows {
			msg := row.(ai.JSONObject)
			switch msg["role"] {
			case "user":
				for _, item := range msg["content"].([]any) {
					part := item.(ai.JSONObject)
					if part["type"] == "text" {
						got = append(got, part["text"].(string))
					} else {
						got = append(got, part["image_url"].(ai.JSONObject)["url"].(string))
					}
				}
			case "tool":
				got = append(got, fmt.Sprint(msg["tool_call_id"], "=", msg["content"]))
			case "system":
				got = append(got, fmt.Sprint(msg["content"]))
			}
		}
		want := []string{"(image omitted: model does not support images)", "2=(tool image omitted: model does not support images)", "1=(no tool output)", "3=No result provided", "update"}
		if vision {
			const first = "data:image/png;base64,YQ=="
			const second = "data:image/png;base64,Yg=="
			want = []string{first, second, "2=(see attached image)", "1=(no tool output)", "3=No result provided", "Attached image(s) from tool result:", second, first, "update"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("vision=%t got %v, want %v", vision, got, want)
		}
	}
}

func TestUserNamesCompletionsResultsAndBridgesImages(t *testing.T) {
	t.Parallel()
	// Given a provider that needs named results and an assistant before the next user.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.Capabilities.SupportsImages = true
	m.Capabilities.Completions.RequiresToolResultName = true
	m.Capabilities.Completions.RequiresAssistantAfterToolResult = true
	input := ai.Context{Messages: []ai.Message{
		ai.AssistantMessage{StopReason: ai.StopReasonToolUse, Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "a", Name: "look", Arguments: ai.JSONObject{}}}},
		ai.ToolResultMessage{ToolCallID: "a", ToolName: "look", Content: ai.UserContentBlocks{ai.ImageContent{MimeType: "image/png", Data: "YQ=="}}},
		ai.UserMessage{Content: ai.UserText("next")},
	}}
	// When a tool returns only an image, the attachment is the first user message.
	client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
		rows := body["messages"].([]any)
		// Then one bridge precedes the attachment, with no second bridge before the user.
		if len(rows) != 5 || rows[0].(ai.JSONObject)["content"] != "" || rows[1].(ai.JSONObject)["name"] != "look" || rows[2].(ai.JSONObject)["content"] != "I have processed the tool results." || rows[3].(ai.JSONObject)["role"] != "user" || rows[4].(ai.JSONObject)["content"] != "next" {
			t.Errorf("unexpected messages: %v", rows)
		}
	})
	if out := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client}).Result(); out.StopReason != ai.StopReasonStop {
		t.Fatal(out.ErrorMessage)
	}
}

func TestUserControlsCompletionsStoreAndUsage(t *testing.T) {
	t.Parallel()
	// Given a custom instance, a namesake and a directory-bound alias.
	const custom = "https://custom.invalid/v1"
	usage := ai.JSONObject{"include_usage": true}
	explicit := ai.JSONObject{"include_usage": false}
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	for _, tc := range []struct {
		id, dir, base         string
		store, stream         *bool
		complete              bool
		params                ai.JSONObject
		wantStore, wantStream any
	}{
		{"ordinary", "", custom, nil, nil, false, nil, false, usage},
		{"baseten", "", custom, nil, nil, false, nil, false, usage},
		{"alias", "baseten", custom, nil, nil, false, nil, nil, usage},
		{"by-url", "", "https://api.DEEPSEEK.com/v1", nil, nil, false, nil, nil, usage},
		{"enabled", "deepseek", custom, new(true), new(false), false, nil, false, nil},
		{"disabled", "openrouter", custom, new(false), new(true), false, nil, nil, usage},
		{"complete", "openrouter", custom, nil, new(true), true, nil, false, nil},
		{"override", "openrouter", custom, new(true), new(false), false, ai.JSONObject{"store": true, "stream_options": explicit}, true, explicit},
	} {
		t.Run(tc.id, func(t *testing.T) {
			reg.SetProvider(c.Provider(ai.ProviderConfig{ID: tc.id, DirectoryID: tc.dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: tc.base, APIKey: "synthetic", Models: []string{"test"}}))
			m := reg.GetModel(tc.id, "test")
			m.Capabilities.Completions.SupportsStore = tc.store
			m.Capabilities.Completions.SupportsUsageInStreaming = tc.stream
			payload := completionStop
			if tc.complete {
				payload = `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
			}
			var body ai.JSONObject
			client := completionTransport(payload, func(_ *http.Request, b ai.JSONObject) { body = b })
			// When the caller requests a stream or a complete JSON response.
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			o := ai.StreamOptions{Fetch: client, SamplingParams: tc.params}
			var out *ai.AssistantMessage
			if tc.complete {
				out = reg.CompleteSimple(t.Context(), m, input, o)
			} else {
				out = reg.StreamSimple(t.Context(), m, input, o).Result()
			}
			if out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then absent fields must be omitted, and explicit request values win.
			for field, want := range (ai.JSONObject{"store": tc.wantStore, "stream_options": tc.wantStream}) {
				if v, ok := body[field]; ok != (want != nil) || !reflect.DeepEqual(v, want) {
					t.Errorf("%s present=%t value=%v want %v", field, ok, v, want)
				}
			}
		})
	}
}

func TestUserBridgesEmptyCompletionsBlocks(t *testing.T) {
	t.Parallel()
	// Given a tool result followed by two empty block lists and a normal user.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.Capabilities.Completions.RequiresAssistantAfterToolResult = true
	input := ai.Context{Messages: []ai.Message{
		ai.AssistantMessage{StopReason: ai.StopReasonToolUse, Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "a", Name: "look", Arguments: ai.JSONObject{}}}},
		ai.ToolResultMessage{ToolCallID: "a", ToolName: "look", Content: ai.UserContentBlocks{ai.TextContent{Text: "ok"}}},
		ai.UserMessage{Content: ai.UserContentBlocks{}},
		ai.UserMessage{Content: ai.UserContentBlocks{ai.TextContent{}}},
		ai.UserMessage{Content: ai.UserText("next")},
	}}
	// When filtering a user leaves no blocks, the previous transcript role is still tool.
	client := completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
		rows := body["messages"].([]any)
		// Then each user gets a bridge, but only the nonempty user is sent.
		bridge := ai.JSONObject{"role": "assistant", "content": "I have processed the tool results."}
		want := []any{bridge, bridge, bridge, ai.JSONObject{"role": "user", "content": "next"}}
		if len(rows) != 6 || !reflect.DeepEqual(rows[2:], want) {
			t.Errorf("messages = %v", rows)
		}
	})
	if out := reg.StreamSimple(t.Context(), m, input, ai.StreamOptions{Fetch: client}).Result(); out.StopReason != ai.StopReasonStop {
		t.Fatal(out.ErrorMessage)
	}
}

func TestUserControlsCompletionsThinking(t *testing.T) {
	t.Parallel()
	// Given a directory alias or an unbound instance with the same name.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	for _, tc := range []struct {
		id, dir string
		level   ai.ThinkingLevel
		want    ai.JSONObject
	}{
		{"openrouter", "", "high", ai.JSONObject{"reasoning_effort": "high"}},
		{"alias", "openrouter", "high", ai.JSONObject{"reasoning": ai.JSONObject{"effort": "high"}}},
		{"default", "openrouter", "", ai.JSONObject{"reasoning": ai.JSONObject{"effort": "none"}}},
		{"off", "deepseek", "off", ai.JSONObject{"thinking": ai.JSONObject{"type": "disabled"}}},
		{"mandatory", "openrouter", "", ai.JSONObject{}},
		{"always", "moonshotai", "", ai.JSONObject{}},
		{"v4", "deepseek", "low", ai.JSONObject{"thinking": ai.JSONObject{"type": "enabled"}, "reasoning_effort": "high"}},
		{"template", "", "high", ai.JSONObject{"chat_template_kwargs": ai.JSONObject{"on": true, "cap": 777.0}, "thinking_budget_tokens": 777.0}},
		{"unsupported", "openrouter", "high", ai.JSONObject{}},
		{"mapped", "openrouter", "high", ai.JSONObject{"reasoning": ai.JSONObject{"effort": "extended"}}},
		{"override", "openrouter", "high", ai.JSONObject{"reasoning": ai.JSONObject{"enabled": false}}},
		{"budget", "", "high", ai.JSONObject{"reasoning_effort": "high", "thinking_budget": 777.0}},
		{"window", "", "high", ai.JSONObject{"reasoning_effort": "high", "thinking_token_budget": 276.0}},
		{"tiny", "", "high", ai.JSONObject{"reasoning_effort": "high"}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			model := "test"
			switch tc.id {
			case "always":
				model = "kimi-k2.7-code"
			case "v4":
				model = "deepseek-v4-pro"
			}
			reg.SetProvider(c.Provider(ai.ProviderConfig{ID: tc.id, DirectoryID: tc.dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://custom.invalid/v1", APIKey: "synthetic", Models: []string{model}}))
			m := reg.GetModel(tc.id, model)
			m.ProviderMeta.Reasoning = tc.id != "unsupported"
			m.Capabilities.ContextWindow = 32768
			m.Capabilities.MaxOutputTokens = 4096
			o := ai.StreamOptions{Thinking: tc.level, ThinkingBudgets: map[ai.ThinkingLevel]int{"high": 777}}
			switch tc.id {
			case "mandatory":
				m.ThinkingLevelMap = ai.ThinkingLevelMap{"off": nil}
			case "template":
				m.Capabilities.Completions = ai.CompletionsCompat{ThinkingFormat: "chat-template", ThinkingTokenBudgetField: "thinking_budget_tokens", ChatTemplateKwargs: ai.JSONObject{"on": ai.JSONObject{"$var": "thinking.enabled"}, "cap": ai.JSONObject{"$var": "thinking.budget"}}}
			case "mapped":
				m.ThinkingLevelMap = ai.ThinkingLevelMap{"high": nil, "xhigh": new("extended")}
			case "override":
				o.SamplingParams = tc.want
			case "budget":
				m.Capabilities.Completions.ThinkingTokenBudgetField = "thinking_budget"
			case "window", "tiny":
				m.Capabilities.Completions.SupportsThinkingTokenBudget = true
				m.Capabilities.ContextWindow = 4096 + 1 + 1300
				if tc.id == "tiny" {
					o.MaxTokens = 1024
				}
			}
			var got ai.JSONObject
			o.Fetch = completionTransport(completionStop, func(_ *http.Request, body ai.JSONObject) {
				got = ai.JSONObject{}
				for _, k := range []string{"reasoning", "reasoning_effort", "thinking", "thinking_budget", "thinking_token_budget", "thinking_budget_tokens", "chat_template_kwargs", "chat_template_args", "enable_thinking"} {
					if v, ok := body[k]; ok {
						got[k] = v
					}
				}
			})
			// When simple streaming reserves context for the answer.
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			if out := reg.StreamSimple(t.Context(), m, input, o).Result(); out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then the request uses the model's format and the remaining budget.
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("thinking fields = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUserFoldsToolDeclarationsAfterCompletionsResults(t *testing.T) {
	t.Parallel()
	// Given a tool call and a system update folded into the request's tool list.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid")
	m := reg.GetModel("local", "test")
	m.Capabilities.Completions = ai.CompletionsCompat{RequiresAssistantAfterToolResult: true, SupportsMidConvoSystemMessages: new(true), SupportsMidConvoToolAdditions: new(false)}
	result := ai.ToolResultMessage{ToolCallID: "a", ToolName: "look", Content: ai.UserContentBlocks{ai.TextContent{Text: "ok"}}}
	update := ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "extra"}}}
	empty := ai.UserMessage{Content: ai.UserContentBlocks{}}
	for _, tc := range []struct {
		name   string
		tail   []ai.Message
		output string
	}{
		{"after", []ai.Message{result, update, empty}, "ok"},
		{"before", []ai.Message{update, result, empty}, "ok"},
		{"normal", []ai.Message{result, update}, "ok"},
		{"missing", []ai.Message{update, empty}, "No result provided"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messages := []ai.Message{ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "look"}}}, ai.AssistantMessage{StopReason: ai.StopReasonToolUse, Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "a", Name: "look", Arguments: ai.JSONObject{}}}}}
			messages = append(messages, tc.tail...)
			messages = append(messages, ai.UserMessage{Content: ai.UserText("next")})
			// When the user continues after a real or synthesized tool result.
			var body ai.JSONObject
			client := completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })
			if out := reg.StreamSimple(t.Context(), m, ai.Context{Messages: messages}, ai.StreamOptions{Fetch: client}).Result(); out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then the folded update separates the roles without adding a wire message.
			rows := body["messages"].([]any)
			want := []any{ai.JSONObject{"role": "tool", "tool_call_id": "a", "content": tc.output}, ai.JSONObject{"role": "user", "content": "next"}}
			if len(rows) != 3 || !reflect.DeepEqual(rows[1:], want) || len(body["tools"].([]any)) != 2 {
				t.Errorf("messages = %v, tools = %v", rows, body["tools"])
			}
		})
	}
}

func TestUserRespectsRequiredOpenRouterThinking(t *testing.T) {
	t.Parallel()
	// Given a pinned model, its directory aliases and custom lookalikes.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	const model = "openai/gpt-5"
	before := c.Models("openrouter")[model]
	for _, tc := range []struct {
		instance, dir, id string
		want              string
	}{
		{"alias", "openrouter", model, ""},
		{"batch", "openrouter", "amazon/ergo-1.0:batch", ""},
		{"optional", "openrouter", "z-ai/glm-5.2", "none"},
		{"unknown", "openrouter", model + "-unknown", "none"},
		{"prefix", "openrouter", "inception/mercury-2-unknown", ""},
		{"explicit", "openrouter", model, "custom"},
		{"request", "openrouter", model, "none"},
		{"disabled", "openrouter", model, ""},
		{"openrouter", "", model, "none"},
		{"another", "deepseek", model, "none"},
	} {
		t.Run(tc.instance, func(t *testing.T) {
			cfg := ai.ProviderConfig{ID: tc.instance, DirectoryID: tc.dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://custom.invalid/v1", APIKey: "synthetic", Models: []string{tc.id}}
			if tc.instance == "disabled" {
				cfg.ModelConfigs = map[string]ai.ModelConfig{tc.id: {ContextWindow: 8192, MaxOutputTokens: 2048, Reasoning: false}}
			}
			reg.SetProvider(c.Provider(cfg))
			m := reg.GetModel(tc.instance, tc.id)
			if tc.instance == "disabled" && (m.ProviderMeta.Reasoning || len(m.ThinkingLevelMap) > 0) {
				t.Fatal("explicit model configuration ignored")
			}
			// Use the same wire format even on unbound instances to isolate the level map.
			m.Capabilities.Completions.ThinkingFormat = "openrouter"
			if tc.instance == "explicit" {
				m.ThinkingLevelMap = ai.ThinkingLevelMap{"off": new("custom")}
			}
			var body ai.JSONObject
			o := ai.StreamOptions{Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
			if tc.instance == "request" {
				o.SamplingParams = ai.JSONObject{"reasoning": ai.JSONObject{"effort": "none"}}
			}
			// When the user sends a default request.
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			if out := reg.StreamSimple(t.Context(), m, input, o).Result(); out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then mandatory reasoning suppresses only the automatic off value.
			got, ok := body["reasoning"]
			if ok != (tc.want != "") || ok && !reflect.DeepEqual(got, ai.JSONObject{"effort": tc.want}) {
				t.Errorf("reasoning = %v, want effort %q", got, tc.want)
			}
		})
	}
	if !reflect.DeepEqual(before, c.Models("openrouter")[model]) {
		t.Fatal("request changed catalog metadata")
	}
}

func TestUserKeepsMercuryToolsEnabled(t *testing.T) {
	t.Parallel()
	// Given a directory alias or a custom instance with the OpenRouter name.
	const mercury = "inception/mercury-2"
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	for _, tc := range []struct {
		name, id, dir   string
		level           ai.ThinkingLevel
		tools, override bool
		want            string
	}{
		{"default", mercury, "openrouter", "", false, false, ""},
		{"tools", mercury, "openrouter", "", true, false, ""},
		{"variant", mercury + ":free", "openrouter", "", true, false, ""},
		{"high", mercury, "openrouter", "high", true, false, "high"},
		{"override", mercury + ":free", "openrouter", "", true, true, "none"},
		{"near", "inception/mercury-1", "openrouter", "", true, false, "none"},
		{"openrouter", mercury, "", "", true, false, "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := ai.CreateModels()
			t.Cleanup(reg.Close)
			reg.SetProvider(c.Provider(ai.ProviderConfig{ID: tc.name, DirectoryID: tc.dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://custom.invalid/v1", APIKey: "synthetic", Models: []string{tc.id}}))
			m := reg.GetModel(tc.name, tc.id)
			// The unbound instance uses the same wire format without provider rules.
			if tc.dir == "" {
				m.Capabilities.Completions.ThinkingFormat = "openrouter"
			}
			var input ai.Context
			if tc.tools {
				input.Messages = append(input.Messages, ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "lookup"}}})
			}
			input.Messages = append(input.Messages, ai.UserMessage{Content: ai.UserText("go")})
			var body ai.JSONObject
			o := ai.StreamOptions{Thinking: tc.level, Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
			if tc.override {
				o.SamplingParams = ai.JSONObject{"reasoning": ai.JSONObject{"effort": "none"}}
			}
			// When the user streams a request with or without a tool.
			if out := reg.StreamSimple(t.Context(), m, input, o).Result(); out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then the default does not put Mercury into instant mode.
			tools, _ := body["tools"].([]any)
			if (len(tools) == 1) != tc.tools {
				t.Errorf("tools = %v", tools)
			}
			got, ok := body["reasoning"]
			if ok != (tc.want != "") || ok && !reflect.DeepEqual(got, ai.JSONObject{"effort": tc.want}) {
				t.Errorf("reasoning = %v, want effort %q", got, tc.want)
			}
		})
	}
}

func TestUserRegistersCompletionsDefaults(t *testing.T) {
	t.Parallel()
	// Given SDK registrations with and without directory metadata.
	const required = "anthropic/claude-fable-5:batch"
	const kimi = "moonshotai/kimi-k2.5"
	catalog := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	lookup := func(string) (string, bool) { return "", false }
	enable := func(m *ai.Model) { m.ProviderMeta.Reasoning = true }
	noop := func(*ai.Model) {}
	override := func(m *ai.Model) {
		m.Capabilities.MaxOutputTokens = 8192
		m.ThinkingLevelMap = ai.ThinkingLevelMap{"off": new("custom")}
	}
	for _, tc := range []struct {
		name, provider, id string
		configure          func(*ai.Model)
		limit              int
		effort             string
	}{
		{"direct", "openrouter", required, nil, 0, ""},
		{"noop", "openrouter", required, noop, 0, ""},
		{"optional", "openrouter", "anthropic/claude-haiku-5.5:batch", nil, 0, "none"},
		{"mercury", "openrouter", "inception/mercury-2", enable, 0, ""},
		{"override", "openrouter", required, override, 8192, "custom"},
		{"kimi", "openrouter", kimi, nil, 4096, ""},
		{"catalog", "openrouter", kimi, nil, 4096, "none"},
		{"limit override", "openrouter", kimi, override, 8192, ""},
		{"deepseek", "deepseek", "deepseek-v4-pro", enable, 0, "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := ai.CreateModels()
			t.Cleanup(reg.Close)
			ids := map[string][]string{tc.provider: {tc.id}}
			keys := map[string]string{tc.provider: "synthetic"}
			if tc.name == "catalog" {
				catalog.RegisterBuiltins(reg, ids, keys, lookup)
			} else {
				ai.RegisterProviders(reg, ids, keys, lookup, tc.configure)
			}
			m := reg.GetModel(tc.provider, tc.id)
			// When a caller streams a request with the registered model.
			var body ai.JSONObject
			o := ai.StreamOptions{Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
			if tc.provider == "deepseek" {
				o.Thinking = "low"
			}
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			if out := reg.StreamSimple(t.Context(), m, input, o).Result(); out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then defaults precede explicit configuration and do not invent SDK capabilities.
			if tc.provider == "deepseek" {
				if body["reasoning_effort"] != tc.effort || m.Capabilities.MaxOutputTokens != 384000 {
					t.Errorf("cap=%d body=%v", m.Capabilities.MaxOutputTokens, body)
				}
				return
			}
			got, ok := body["reasoning"]
			if ok != (tc.effort != "") || ok && !reflect.DeepEqual(got, ai.JSONObject{"effort": tc.effort}) {
				t.Errorf("reasoning=%v, want effort %q", got, tc.effort)
			}
			if tc.limit != 0 && body["max_completion_tokens"] != float64(tc.limit) {
				t.Errorf("limit=%v, want %d", body["max_completion_tokens"], tc.limit)
			}
		})
	}
}

func TestUserRefreshesOpenRouterThinkingLevels(t *testing.T) {
	t.Parallel()
	// Given a bound alias whose two models have not yet appeared in the directory.
	const pro = "openai/gpt-5.2-pro:batch"
	const claude = "anthropic/claude-fable-5:batch"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"openrouter":{"npm":"@openrouter/ai-sdk-provider","api":"https://custom.invalid/v1","models":{
 "openai/gpt-5.2-pro:batch":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["low","high"]}],"limit":{"context":32768,"output":8192}},
 "anthropic/claude-fable-5:batch":{"reasoning":true,"limit":{"context":32768,"output":8192}}}}}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "models.json")
	c := ai.NewCatalog(ai.CatalogOptions{SourceURL: srv.URL, CachePath: path})
	check := func(t *testing.T, model string, level ai.ThinkingLevel, want string) {
		t.Helper()
		reg := ai.CreateModels()
		t.Cleanup(reg.Close)
		reg.SetProvider(c.Provider(ai.ProviderConfig{ID: "alias", DirectoryID: "openrouter", API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://custom.invalid/v1", Models: []string{model}, APIKey: "synthetic"}))
		m := reg.GetModel("alias", model)
		var body ai.JSONObject
		o := ai.StreamOptions{Thinking: level, Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
		input := ai.Context{Messages: []ai.Message{ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "lookup"}}}, ai.UserMessage{Content: ai.UserText("go")}}}
		if out := reg.StreamSimple(t.Context(), m, input, o).Result(); out.StopReason != ai.StopReasonStop {
			t.Fatal(out.ErrorMessage)
		}
		got, ok := body["reasoning"]
		if body["tools"] == nil || ok != (want != "") || ok && !reflect.DeepEqual(got, ai.JSONObject{"effort": want}) {
			t.Errorf("%s level %q got %v, want %q", model, level, got, want)
		}
	}
	// When a caller requests off or a level below the supported range.
	check(t, claude, "off", "low")
	check(t, pro, "minimal", "medium")
	check(t, pro, "low", "medium")
	check(t, pro, "", "")
	check(t, pro, "high", "high")
	// Then fresh metadata replaces the fallback, even when it omits the level map.
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("missing refresh")
	}
	check(t, pro, "off", "low")
	check(t, claude, "off", "minimal")
	c = ai.NewCatalog(ai.CatalogOptions{SourceURL: srv.URL, CachePath: path, Offline: true})
	check(t, pro, "off", "low")
}

func TestUserFinishesCompletionsStream(t *testing.T) {
	t.Parallel()
	// Given a usage snapshot on the choice, and a tool whose first fragment has no arguments.
	const text = `data: {"choices":[{"index":0,"delta":{"content":"ok"},"usage":{"prompt_tokens":12,"cached_tokens":3,"completion_tokens":2}}]}

`
	const tool = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"find","arguments":""}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":1}"}}]}}]}

`
	const end = `data: {"choices":[{"delta":{},"finish_reason":"stop","usage":{"prompt_tokens":100}}],"usage":{"prompt_tokens":8}}

`
	const tail = `data: {"choices":[],"usage":{"prompt_tokens":7,"prompt_tokens_details":{"cache_write_tokens":2}}}

`
	for _, tc := range []struct {
		name, wire string
		required   *bool
		stop       ai.StopReason
		events     string
		input      int
	}{
		{"required", text, nil, ai.StopReasonError, "start text_start text_delta text_end error", 9},
		{"optional", text, new(false), ai.StopReasonStop, "start text_start text_delta text_end done", 9},
		{"chunk wins", text + end, new(false), ai.StopReasonStop, "start text_start text_delta text_end done", 8},
		{"last snapshot", text + end + tail + tail, nil, ai.StopReasonStop, "start text_start text_delta text_end done", 5},
		{"tool", tool, new(false), ai.StopReasonToolUse, "start toolcall_start toolcall_delta toolcall_delta toolcall_end done", 0},
		{"incomplete", tool, new(true), ai.StopReasonError, "start toolcall_start toolcall_delta toolcall_delta toolcall_end error", 0},
		{"interrupted", text, new(false), ai.StopReasonError, "start text_start text_delta error", 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := relayModels(t, ai.APIOpenAICompletions, "https://local.invalid")
			m := reg.GetModel("local", "test")
			m.Capabilities.Completions.SupportsFinishReason = tc.required
			client := completionTransport(tc.wire, func(*http.Request, ai.JSONObject) {})
			if tc.name == "interrupted" {
				client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
					body := io.MultiReader(strings.NewReader(tc.wire), iotest.ErrReader(io.ErrUnexpectedEOF))
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(body)}, nil
				})
			}
			// When the stream ends or fails, only clean EOF can use the optional finish fallback.
			stream := reg.StreamSimple(t.Context(), m, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}, ai.StreamOptions{Fetch: client})
			var events []string
			for e := range stream.Events(t.Context()) {
				events = append(events, string(e.Type))
			}
			got := stream.Result()
			if strings.Join(events, " ") != tc.events || got.StopReason != tc.stop || got.Usage.Input != tc.input {
				t.Fatalf("events %v, result %+v", events, got)
			}
			if tc.stop == ai.StopReasonToolUse {
				call := got.Content[0].(ai.ToolCall)
				if call.ID != "a" || call.Name != "find" || call.Arguments["q"] != float64(1) {
					t.Fatalf("tool %+v", call)
				}
			}
		})
	}
}

func TestUserSeesOpenRouterNativeStreamFailure(t *testing.T) {
	t.Parallel()
	// Given an upstream failure normalized to stop, followed by a repeated finish.
	const wire = `data: {"choices":[{"delta":{"reasoning_content":"think"},"finish_reason":"stop","native_finish_reason":"MALFORMED_RESPONSE"}]}

data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

`
	for _, tc := range []struct {
		id, directory, base string
		stop                ai.StopReason
		raw                 string
	}{
		{"alias", "openrouter", "https://local.invalid", ai.StopReasonError, "stop.MALFORMED_RESPONSE"},
		{"manual", "", "https://openrouter.ai/api/v1", ai.StopReasonError, "stop.MALFORMED_RESPONSE"},
		{"regional", "", "https://eu.openrouter.ai/api/v1", ai.StopReasonError, "stop.MALFORMED_RESPONSE"},
		{"openrouter", "", "https://local.invalid", ai.StopReasonStop, "stop"},
	} {
		reg := ai.CreateModels()
		t.Cleanup(reg.Close)
		reg.SetProvider(ai.NewCatalog(ai.CatalogOptions{Offline: true}).Provider(ai.ProviderConfig{ID: tc.id, DirectoryID: tc.directory, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: tc.base, Models: []string{"test"}, APIKey: "fixture"}))
		m := reg.GetModel(tc.id, "test")
		client := completionTransport(wire, func(req *http.Request, body ai.JSONObject) {
			if body["prompt_cache_key"] != nil || req.Header.Get("X-Session-Id") != "" {
				t.Error("unexpected session disclosure")
			}
		})
		got := reg.StreamCompletions(t.Context(), m, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}, ai.StreamOptions{Fetch: client, SessionID: "isolated"}).Result()
		if got.StopReason != tc.stop || got.RawStopReason != tc.raw {
			t.Errorf("directory %q: %+v", tc.directory, got)
		}
	}
}

func TestUserControlsCompletionsToolStreaming(t *testing.T) {
	t.Parallel()
	// Given a real tool and either a coding plan, a different model, or a manual namesake.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	const model = "glm-5.3"
	for _, tc := range []struct {
		id, dir, model string
		enabled        *bool
		complete       bool
		params         ai.JSONObject
		want           any
	}{
		{"alias", "zai", model, nil, false, nil, true},
		{"china", "zai-coding-cn", "glm-5.3-flash", nil, false, nil, true},
		{"plan", "zai-coding-plan", "glm-5.4", nil, false, nil, true},
		{"cn-plan", "zhipuai-coding-plan", model, nil, false, nil, true},
		{"other-model", "zai", "glm-5.3-flashx", nil, false, nil, nil},
		{"zai", "", model, nil, false, nil, nil},
		{"other", "zhipuai", model, nil, false, nil, nil},
		{"off", "zai", model, new(false), false, nil, nil},
		{"on", "", model, new(true), false, nil, true},
		{"override", "zai", model, nil, false, ai.JSONObject{"tool_stream": false}, false},
		{"json", "zai", model, new(true), true, nil, nil},
	} {
		t.Run(tc.id, func(t *testing.T) {
			reg.SetProvider(c.Provider(ai.ProviderConfig{ID: tc.id, DirectoryID: tc.dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://api.z.ai/api/coding/paas/v4", Models: []string{tc.model}, APIKey: "fixture"}))
			m := reg.GetModel(tc.id, tc.model)
			m.Capabilities.Completions.ZaiToolStream = tc.enabled
			payload := completionStop
			if tc.complete {
				payload = `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
			}
			var body ai.JSONObject
			client := completionTransport(payload, func(_ *http.Request, b ai.JSONObject) { body = b })
			input := ai.Context{Tools: []ai.ToolSchema{{Name: "find", Parameters: ai.JSONObject{"type": "object"}}}, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			o := ai.StreamOptions{Fetch: client, SamplingParams: tc.params}
			// When the provider receives a stream or a non-streaming request.
			var out *ai.AssistantMessage
			if tc.complete {
				out = reg.CompleteSimple(t.Context(), m, input, o)
			} else {
				out = reg.StreamSimple(t.Context(), m, input, o).Result()
			}
			if out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then explicit request fields win, and a disabled default is omitted.
			if v, ok := body["tool_stream"]; ok != (tc.want != nil) || v != tc.want || body["stream"] != !tc.complete || len(body["tools"].([]any)) != 1 {
				t.Errorf("tool_stream want %v, request %v", tc.want, body)
			}
		})
	}
}

func TestUserReplaysCompletionsToolHistoryWithoutDeclarations(t *testing.T) {
	t.Parallel()
	reg := relayModels(t, ai.APIOpenAICompletions, "https://local.invalid")
	m := reg.GetModel("local", "test")
	m.Capabilities.Completions = ai.CompletionsCompat{ZaiToolStream: new(true), RequiresToolsWithToolHistory: true, SupportsMidConvoSystemMessages: new(true), SupportsMidConvoToolAdditions: new(true)}
	user := ai.UserMessage{Content: ai.UserText("go")}
	call := ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "a", Name: "find", Arguments: ai.JSONObject{}}}, StopReason: ai.StopReasonToolUse}
	result := ai.ToolResultMessage{ToolCallID: "a", ToolName: "find", Content: ai.UserContentBlocks{ai.TextContent{Text: "ok"}}}
	add := ai.SystemMessage{ToolsAdded: []ai.ToolSchema{{Name: "find", Parameters: ai.JSONObject{"type": "object"}}}}
	remove := ai.SystemMessage{ToolsRemoved: []ai.ToolReference{{Name: "find"}}}
	for _, tc := range []struct {
		name     string
		messages []ai.Message
		empty    bool
	}{
		{"call", []ai.Message{user, call, user}, true},
		{"result", []ai.Message{user, result, user}, true},
		{"removed", []ai.Message{add, user, call, result, remove, user}, true},
		{"mid", []ai.Message{user, add, user}, false},
		{"declarations only", []ai.Message{add, user, remove, user}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body ai.JSONObject
			client := completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })
			out := reg.StreamSimple(t.Context(), m, ai.Context{Messages: tc.messages}, ai.StreamOptions{Fetch: client}).Result()
			if out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Only a call or result requires an empty list. Neither case streams tools.
			tools, ok := body["tools"]
			if _, sent := body["tool_stream"]; sent || ok != tc.empty || ok && !reflect.DeepEqual(tools, []any{}) {
				t.Errorf("request %v", body)
			}
		})
	}
}

func TestUserReceivesOpenRouterFinishAttribution(t *testing.T) {
	t.Parallel()
	// A later native reason affects empty output, but only another finish can change attribution.
	const finish = `data: {"choices":[{"delta":{"reasoning_content":"think"},"finish_reason":"stop"}]}

`
	const native = `data: {"choices":[{"delta":{},"native_finish_reason":"StOp"}]}

`
	const malformed = `data: {"choices":[{"delta":{},"native_finish_reason":"MALFORMED_RESPONSE"}]}

`
	const usage = `data: {"choices":[],"usage":{"completion_tokens":7}}

`
	for _, tc := range []struct {
		name, wire, raw string
		stop            ai.StopReason
	}{
		{"late", finish + native, "stop", ai.StopReasonStop},
		{"replace", native + finish + malformed, "stop.StOp", ai.StopReasonError},
		{"repeat", native + finish + malformed + finish, "stop.MALFORMED_RESPONSE", ai.StopReasonError},
		{"recovered", malformed + finish + native, "stop.MALFORMED_RESPONSE", ai.StopReasonStop},
		{"interrupted", native + finish + malformed, "stop.StOp", ai.StopReasonError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := relayModels(t, ai.APIOpenAICompletions, "https://local.invalid")
			m := reg.GetModel("local", "test")
			m.ProviderMeta.DirectoryID = "openrouter"
			wire := tc.wire + usage
			client := completionTransport(wire, func(*http.Request, ai.JSONObject) {})
			if tc.name == "interrupted" {
				client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
					body := io.MultiReader(strings.NewReader(wire), iotest.ErrReader(io.ErrUnexpectedEOF))
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(body)}, nil
				})
			}
			got := reg.StreamCompletions(t.Context(), m, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}, ai.StreamOptions{Fetch: client}).Result()
			if got.RawStopReason != tc.raw || got.StopReason != tc.stop || got.Usage.Output != 7 || tc.name == "interrupted" && !strings.Contains(got.ErrorMessage, io.ErrUnexpectedEOF.Error()) {
				t.Fatalf("result %+v", got)
			}
		})
	}
}

func TestUserSelectsZaiCodingPlanEffort(t *testing.T) {
	t.Parallel()
	catalog := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	lookup := func(string) (string, bool) { return "", false }
	const model = "glm-5.3"
	disable := func(m *ai.Model) { m.ProviderMeta.Reasoning = false; m.Capabilities.MaxOutputTokens = 777 }
	for _, tc := range []struct {
		name, provider   string
		level            ai.ThinkingLevel
		configure        func(*ai.Model)
		thinking, effort any
		limit            int
	}{
		{"default", "zai", "", nil, "disabled", nil, 131072},
		{"low", "zai-coding-cn", "minimal", nil, "enabled", "low", 131072},
		{"high", "zai", "medium", func(*ai.Model) {}, "enabled", "high", 131072},
		{"max", "zai-coding-cn", "xhigh", nil, "enabled", "max", 131072},
		{"callback", "zai", "high", disable, nil, nil, 777},
		{"catalog", "zai", "off", nil, "disabled", nil, 131072},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := ai.CreateModels()
			t.Cleanup(reg.Close)
			ids := map[string][]string{tc.provider: {model}}
			keys := map[string]string{tc.provider: "fixture"}
			if tc.name == "catalog" {
				catalog.RegisterBuiltins(reg, ids, keys, lookup)
			} else {
				ai.RegisterProviders(reg, ids, keys, lookup, tc.configure)
			}
			var body ai.JSONObject
			o := ai.StreamOptions{Thinking: tc.level, Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
			out := reg.StreamSimple(t.Context(), reg.GetModel(tc.provider, model), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}, o).Result()
			thinking, _ := body["thinking"].(ai.JSONObject)
			if out.StopReason != ai.StopReasonStop || thinking["type"] != tc.thinking || body["reasoning_effort"] != tc.effort || body["max_tokens"] != float64(tc.limit) || body["store"] != nil {
				t.Errorf("%s request %v", out.ErrorMessage, body)
			}
		})
	}
}

func TestUserRequiresStrictZaiCodingPlanTools(t *testing.T) {
	t.Parallel()
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	reg := ai.CreateModels()
	t.Cleanup(reg.Close)
	const model = "glm-5.4"
	for _, tc := range []struct {
		id, dir, model   string
		disable, allowed bool
	}{
		{"alias", "zai-coding-plan", model, false, true},
		{"china", "zhipuai-coding-plan", model, false, true},
		{"zai-coding-plan", "", model, false, false},
		{"other", "zai-coding-plan", "glm-5.3-flashx", false, false},
		{"disabled", "zai-coding-plan", model, true, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			reg.SetProvider(c.Provider(ai.ProviderConfig{ID: tc.id, DirectoryID: tc.dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: "https://custom.invalid", Models: []string{tc.model}, APIKey: "fixture"}))
			m := reg.GetModel(tc.id, tc.model)
			if tc.disable {
				m.Capabilities.Completions.SupportsStrictMode = new(false)
			}
			input := ai.Context{Tools: []ai.ToolSchema{{Name: "find", Parameters: ai.JSONObject{"type": "object", "properties": ai.JSONObject{}}, ConstrainedSampling: ai.ConstrainedSampling{Type: "json_schema", Strict: "require"}}}, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			var body ai.JSONObject
			o := ai.StreamOptions{Thinking: "medium", Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
			out := reg.StreamSimple(t.Context(), m, input, o).Result()
			if !tc.allowed {
				if body != nil || out.StopReason != ai.StopReasonError {
					t.Fatalf("unexpected request %v", body)
				}
				return
			}
			if out.StopReason != ai.StopReasonStop || body["reasoning_effort"] != "high" || body["store"] != nil || body["max_tokens"] == nil || body["tools"].([]any)[0].(ai.JSONObject)["function"].(ai.JSONObject)["strict"] != true {
				t.Errorf("%s request %v", out.ErrorMessage, body)
			}
		})
	}
}

func TestUserRefreshesZaiCodingPlanAfterModelRemoval(t *testing.T) {
	t.Parallel()
	// Given a saved selection and a directory that drops only the selected model.
	const plan = "https://api.z.ai/api/coding/paas/v4"
	const general = "https://api.z.ai/api/paas/v4"
	const model = "glm-5.3"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		row := ""
		if r.Header.Get("If-None-Match") == "" {
			w.Header().Set("ETag", "original")
			row = `,"glm-5.3":{"reasoning":true,"limit":{"context":262144,"output":8192}}`
		}
		_, _ = fmt.Fprintf(w, `{"zai":{"npm":"@ai-sdk/openai-compatible","api":%q,"models":{"other":{"limit":{"context":32768}}%s}}}`, plan, row)
	}))
	defer srv.Close()
	opts := ai.CatalogOptions{SourceURL: srv.URL, CachePath: filepath.Join(t.TempDir(), "cache.json")}
	catalog := ai.NewCatalog(opts)
	if !catalog.SyncIfStale(t.Context()) {
		t.Fatal("missing initial catalog")
	}
	check := func(t *testing.T, dir, base string, limit int, kind string, effort any) {
		t.Helper()
		reg := ai.CreateModels()
		defer reg.Close()
		reg.SetProvider(catalog.Provider(ai.ProviderConfig{ID: "saved", DirectoryID: dir, API: ai.APIOpenAICompletions, APIMode: ai.APIExplicit, BaseURL: base, Models: []string{model}, APIKey: "fixture"}))
		var body ai.JSONObject
		o := ai.StreamOptions{Thinking: "off", Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
		out := reg.StreamSimple(t.Context(), reg.GetModel("saved", model), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}, o).Result()
		thinking, _ := body["thinking"].(ai.JSONObject)
		if out.StopReason != ai.StopReasonStop || thinking["type"] != kind || body["reasoning_effort"] != effort || body["max_tokens"] != float64(limit) {
			t.Errorf("%s %s: %s %v", dir, base, out.ErrorMessage, body)
		}
	}
	check(t, "zai", plan, 8192, "disabled", nil)
	// When a stale snapshot refreshes and the user reopens it offline.
	raw, err := os.ReadFile(opts.CachePath)
	if err != nil {
		t.Fatal(err)
	}
	var cache ai.JSONObject
	if err := json.Unmarshal(raw, &cache); err != nil {
		t.Fatal(err)
	}
	cache["fetchedAt"] = 1
	raw, err = json.Marshal(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.CachePath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	catalog = ai.NewCatalog(opts)
	if !catalog.SyncIfStale(t.Context()) {
		t.Fatal("missing refresh")
	}
	// Then only a known plan can force reasoning on the missing model.
	for _, stage := range []string{"refreshed", "offline"} {
		t.Run(stage, func(t *testing.T) {
			if stage == "offline" {
				opts.Offline = true
				catalog = ai.NewCatalog(opts)
			}
			if _, ok := catalog.Model("zai", model); ok || len(catalog.Models("zai")) != 1 {
				t.Fatal("expected only the unrelated row")
			}
			for _, base := range []string{general, "https://custom.invalid", "https://api.z.ai.invalid/api/coding/paas/v4", plan + "-proxy"} {
				check(t, "zai", base, 65536, "disabled", nil)
			}
			check(t, "zai", plan, 131072, "enabled", "low")
			for _, dir := range []string{"zai-coding-plan", "zai-coding-cn", "zhipuai-coding-plan"} {
				check(t, dir, "https://custom.invalid", 131072, "enabled", "low")
			}
		})
	}
}

func TestUserRoutesCompletions(t *testing.T) {
	t.Parallel()
	// Given independent requests through the same unbound SDK registration.
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid/v1")
	const router = `{"only":["a"],"order":[],"allow_fallbacks":false,"zdr":true,"max_price":{"prompt":"0.05","completion":2},"extension":{"key":null}}`
	const both = `{"openRouterRouting":` + router + `,"vercelGatewayRouting":{"only":[],"order":["b"],"ignore":["a"]}}`
	const gateway = `{"gateway":{"only":[],"order":["b"]}}`
	params := func(tag string) ai.JSONObject {
		return ai.JSONObject{"provider": ai.JSONObject{"id": tag}, "providerOptions": ai.JSONObject{"id": tag}}
	}
	for _, tc := range []struct {
		name, config, provider, options string
		model, level, request           ai.JSONObject
	}{
		{"absent", `{}`, "", "", nil, nil, nil},
		{"empty", `{"openRouterRouting":{},"vercelGatewayRouting":{}}`, `{}`, "", nil, nil, nil},
		{"only", `{"vercelGatewayRouting":{"only":[]}}`, "", `{"gateway":{"only":[]}}`, nil, nil, nil},
		{"order", `{"vercelGatewayRouting":{"order":[]}}`, "", `{"gateway":{"order":[]}}`, nil, nil, nil},
		{"combined", both, router, gateway, nil, nil, nil},
		{"model", both, `{"id":"model"}`, `{"id":"model"}`, params("model"), nil, nil},
		{"level", both, `{"id":"level"}`, `{"id":"level"}`, params("model"), params("level"), nil},
		{"request", both, `{"id":"request"}`, `{"id":"request"}`, params("model"), params("level"), params("request")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := *reg.GetModel("local", "test")
			m.ProviderMeta.Reasoning = true
			m.Capabilities.MaxThinking = ai.ThinkingLevelHigh
			if err := json.Unmarshal([]byte(tc.config), &m.Capabilities.Completions); err != nil {
				t.Fatal(err)
			}
			m.SamplingParams = tc.model
			m.SamplingParamsByThinkingLevel = map[ai.ModelThinkingLevel]ai.JSONObject{"high": tc.level}
			// When the caller supplies routing preferences and sampling overrides.
			var body ai.JSONObject
			o := ai.StreamOptions{Thinking: "high", SamplingParams: tc.request, Fetch: completionTransport(completionStop, func(_ *http.Request, b ai.JSONObject) { body = b })}
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			if out := reg.StreamSimple(t.Context(), &m, input, o).Result(); out.StopReason != ai.StopReasonStop {
				t.Fatal(out.ErrorMessage)
			}
			// Then each override replaces its entire field and empty lists survive.
			for key, raw := range map[string]string{"provider": tc.provider, "providerOptions": tc.options} {
				var want ai.JSONObject
				if raw != "" {
					if err := json.Unmarshal([]byte(raw), &want); err != nil {
						t.Fatal(err)
					}
				}
				if got, ok := body[key]; ok != (raw != "") || ok && !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %v, want %s", key, got, raw)
				}
			}
		})
	}
}

func TestCompletionsProviderRequestDeterministicJSON(t *testing.T) {
	t.Parallel()
	reg := relayModels(t, ai.APIOpenAICompletions, "https://custom.invalid/v1")
	model := reg.GetModel("local", "test")
	input := ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}},
		Tools: []ai.ToolSchema{
			{
				Name:        "alpha",
				Description: "first tool",
				Parameters: ai.JSONObject{
					"type": "object",
					"properties": ai.JSONObject{
						"zeta":  ai.JSONObject{"type": "string", "description": "last key"},
						"alpha": ai.JSONObject{"type": "number", "description": "first key"},
						"mid":   ai.JSONObject{"type": "boolean", "description": "middle key"},
					},
					"required": []string{"alpha", "zeta"},
				},
			},
			{
				Name:        "beta",
				Description: "second tool",
				Parameters: ai.JSONObject{
					"type": "object",
					"properties": ai.JSONObject{
						"one":   ai.JSONObject{"type": "string"},
						"two":   ai.JSONObject{"type": "string"},
						"three": ai.JSONObject{"type": "string"},
					},
				},
			},
		},
	}

	var first string
	for i := range 10 {
		var raw string
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			raw = string(data)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(completionStop)),
			}, nil
		})}
		if out := reg.StreamSimple(t.Context(), model, input, ai.StreamOptions{Fetch: client}).Result(); out.StopReason != ai.StopReasonStop {
			t.Fatal(out.ErrorMessage)
		}
		if i == 0 {
			first = raw
			continue
		}
		if raw != first {
			t.Fatalf("request %d body changed:\nfirst: %s\ngot:   %s", i, first, raw)
		}
	}
}
