package ai_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserStreamsGoogleToolCall(t *testing.T) {
	t.Parallel()
	// Given a Google model and a stream with separate usage and stop events.
	m := &ai.Model{ID: "gemini-4-argon", ProviderMeta: ai.ProviderMetadata{ProviderID: "google", API: "google-generative-ai", Reasoning: true}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://generativelanguage.googleapis.com/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse" || r.Header.Get("x-goog-api-key") != "synthetic" || r.Header.Get("Authorization") != "" {
			t.Error("wrong Google target or authentication")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		for _, want := range []string{`"systemInstruction"`, `"text":"rules"`, `"maxOutputTokens":512`, `"thinkingLevel":"HIGH"`, `"parametersJsonSchema"`, `"enum":["a"]`} {
			if !strings.Contains(string(body), want) {
				t.Errorf("missing %s in %s", want, body)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`data: {"responseId":"first","candidates":[{"content":{"parts":[{"thought":true,"text":"plan","thoughtSignature":"YWJj"},{"text":"ok","thoughtSignature":"ZGVm"}]}}]}

data: {"responseId":"second","candidates":[{"content":{"parts":[{"functionCall":{"id":"a","name":"lookup","args":{"key":"a"}},"thoughtSignature":"YWJj"}]},"finishReason":"STOP"}]}

data: {"usageMetadata":{"promptTokenCount":20,"cachedContentTokenCount":6,"thoughtsTokenCount":3,"candidatesTokenCount":7,"totalTokenCount":30}}

`))}, nil
	})}
	// When a caller asks for a tool and high reasoning.
	input := ai.Context{SystemPrompt: "rules", Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}, Tools: []ai.ToolSchema{{Name: "lookup", Parameters: ai.JSONObject{"type": "object", "properties": ai.JSONObject{"key": ai.JSONObject{"const": "a"}}}}}}
	stream, err := ai.StreamProvider(t.Context(), m, ai.NormalizeContext(input), ai.StreamOptions{APIKey: "synthetic", Fetch: client, Thinking: ai.ThinkingLevelHigh, MaxTokens: 512})
	if err != nil {
		t.Fatal(err)
	}
	// Then deltas, signatures, tool arguments and token totals survive.
	var events []ai.AssistantEventType
	for e := range stream.Events(t.Context()) {
		events = append(events, e.Type)
		if e.Type == ai.EventTextEnd && e.ContentIndex != 1 || e.Type == ai.EventToolCallEnd && e.ContentIndex != 2 {
			t.Errorf("%s ended at index %d", e.Type, e.ContentIndex)
		}
		if e.Type == ai.EventToolCallDelta && (e.ContentIndex != 2 || e.Delta != `{"key":"a"}`) {
			t.Errorf("tool delta at index %d: %s", e.ContentIndex, e.Delta)
		}
	}
	got := stream.Result()
	if !slices.Equal(events, []ai.AssistantEventType{"start", "thinking_start", "thinking_delta", "thinking_end", "text_start", "text_delta", "text_end", "toolcall_start", "toolcall_delta", "toolcall_end", "done"}) || got.ResponseID != "first" || got.StopReason != ai.StopReasonToolUse || len(got.Content) != 3 {
		t.Fatalf("%v %+v", events, got)
	}
	call, ok := got.Content[2].(ai.ToolCall)
	if got.Content[1] != (ai.TextContent{Text: "ok", TextSignature: "ZGVm"}) || !ok || call.ID != "a" || call.Arguments["key"] != "a" || call.ThoughtSignature != "YWJj" || got.Content[0] != (ai.ThinkingContent{Thinking: "plan", ThinkingSignature: "YWJj"}) {
		t.Fatalf("%+v", got.Content)
	}
	u := got.Usage
	if u.Input != 14 || u.Output != 10 || u.TotalTokens != 30 || u.CacheRead != 6 || u.CacheWrite != 0 || u.Reasoning == nil || *u.Reasoning != 3 {
		t.Fatalf("%+v", u)
	}
}

func TestUserReceivesGoogleStopReasons(t *testing.T) {
	t.Parallel()
	// Given Google terminal events and incomplete streams.
	for _, tc := range []struct {
		data   string
		stop   ai.StopReason
		detail string
	}{
		{`{"candidates":[{"finishReason":"CONTINUATION"}]}`, ai.StopReasonLength, ""},
		{`{"candidates":[{"finishReason":"MAX_TOKENS"}]}`, ai.StopReasonLength, ""},
		{`{"candidates":[{"finishReason":"SAFETY"}]}`, ai.StopReasonError, "SAFETY"},
		{`{"promptFeedback":{"blockReason":"BLOCKLIST"}}`, ai.StopReasonError, "BLOCKLIST"},
		{`{"error":{"code":429,"message":"busy"}}`, ai.StopReasonError, "busy"},
		{`{"candidates":[]}`, ai.StopReasonError, "terminal"},
	} {
		// When a provider replies once.
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf("data: %s\n\n", tc.data)))}, nil
		})}
		m := &ai.Model{ID: "gemini-2.5-flash", ProviderMeta: ai.ProviderMetadata{ProviderID: "google", API: "google-generative-ai"}}
		s, err := ai.StreamProvider(t.Context(), m, ai.NormalizeContext(ai.Context{}), ai.StreamOptions{Fetch: client, APIKey: "synthetic"})
		if err != nil {
			t.Fatal(err)
		}
		// Then length, filtering and failures remain distinguishable.
		if got := s.Result(); got.StopReason != tc.stop || !strings.Contains(got.ErrorMessage, tc.detail) {
			t.Errorf("%s: %+v", tc.data, got)
		}
	}
}

func TestUserGoogleSessionBoundaries(t *testing.T) {
	t.Parallel()
	// Given an OpenCode account, including custom endpoints and caller headers.
	const zen = "https://opencode.ai/inference/google/v1beta"
	const goBase = "https://opencode.ai/inference/go/google/v1beta"
	for _, tc := range []struct {
		directory, base string
		headers         map[string]string
		want            string
	}{
		{"opencode", zen, nil, "session"},
		{"opencode", zen, map[string]string{"X-OPENCODE-session": ""}, ""},
		{"opencode", zen, map[string]string{"x-opencode-session": "override"}, "override"},
		{"opencode-go", goBase, nil, "session"},
		{"opencode-go", goBase, map[string]string{"X-OPENCODE-session": ""}, ""},
		{"opencode-go", goBase, map[string]string{"x-opencode-session": "override"}, "override"},
		{"opencode-go", goBase + "/custom", nil, ""},
		{"opencode", "https://opencode.ai.invalid/inference/google/v1beta", nil, ""},
		{"opencode-go", zen, nil, ""},
		{"custom", goBase, nil, ""},
	} {
		m := &ai.Model{ID: "gemini-4-argon", ProviderMeta: ai.ProviderMetadata{ProviderID: "fixture", DirectoryID: tc.directory, BaseURL: tc.base, API: ai.APIGoogleGenerativeAI}}
		// When the endpoint attempts a cross-origin redirect.
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != tc.base+"/models/gemini-4-argon:streamGenerateContent?alt=sse" || r.Header.Get("x-opencode-session") != tc.want || tc.want == "" && r.Header.Values("x-opencode-session") != nil {
				t.Errorf("wrong target or session header for %s at %s", tc.directory, r.URL)
			}
			return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://other.invalid"}}, Body: http.NoBody}, nil
		})}
		s, err := ai.StreamProvider(t.Context(), m, ai.NormalizeContext(ai.Context{}), ai.StreamOptions{Fetch: client, APIKey: "synthetic", SessionID: "session", Headers: tc.headers})
		if err != nil {
			t.Fatal(err)
		}
		// Then the caller receives the redirect without sending another request.
		if got := s.Result(); got.FailureResponse == nil || got.FailureResponse.Status != http.StatusTemporaryRedirect {
			t.Errorf("missing redirect: %+v", got)
		}
	}
}

func TestUserGoogleThinkingBudgets(t *testing.T) {
	t.Parallel()
	// Given catalog constraints and an explicit or omitted reasoning level.
	for _, tc := range []struct {
		id     string
		level  ai.ThinkingLevel
		levels ai.ThinkingLevelMap
		want   string
	}{
		{"gemini-2.5-flash", "", nil, `"thinkingBudget":0`},
		{"gemini-2.5-flash-lite", "minimal", nil, `"thinkingBudget":512`},
		{"gemini-2.5-pro", "high", nil, `"thinkingBudget":32768`},
		{"deep-research-max-preview-04-2026", "low", nil, `"thinkingBudget":-1`},
		{"gemini-4-argon", "", ai.ThinkingLevelMap{"off": nil, "minimal": nil}, `"thinkingLevel":"LOW"`},
		{"gemini-4-neon", "max", ai.ThinkingLevelMap{"xhigh": new("xhigh")}, `"thinkingLevel":"XHIGH"`},
	} {
		m := &ai.Model{ID: tc.id, ProviderMeta: ai.ProviderMetadata{ProviderID: "google", API: ai.APIGoogleGenerativeAI, Reasoning: true}, ThinkingLevelMap: tc.levels, Capabilities: ai.ModelCapabilities{MaxOutputTokens: 65536}}
		// When the caller uses the model's default output limit.
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			// Then use the supported budget or level and request thoughts only when enabled.
			body := string(raw)
			if !strings.Contains(body, tc.want) || !strings.Contains(body, `"maxOutputTokens":65536`) || strings.Contains(body, `"includeThoughts":true`) != (tc.level != "") {
				t.Errorf("%s %s: %s", tc.id, tc.level, body)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"))}, nil
		})}
		stream, err := ai.StreamProvider(t.Context(), m, ai.NormalizeContext(ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}}), ai.StreamOptions{Fetch: client, APIKey: "synthetic", Thinking: tc.level})
		if err != nil {
			t.Fatal(err)
		}
		if got := stream.Result(); got.StopReason != ai.StopReasonStop {
			t.Fatal(got.ErrorMessage)
		}
	}
}

func TestUserGoogleAccountsAndSessions(t *testing.T) {
	t.Parallel()
	// Given two accounts for the same catalog model and a fixed-protocol override.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	models := ai.CreateModels()
	defer models.Close()
	const id = "gemini-4-argon"
	for _, account := range []string{"first", "second", "fixed"} {
		mode := ai.APIAuto
		if account == "fixed" {
			mode = ai.APIExplicit
		}
		models.SetProvider(c.Provider(ai.ProviderConfig{ID: account, DirectoryID: "opencode-go", API: ai.APIOpenAICompletions, APIMode: mode, BaseURL: "https://opencode.ai/inference/go/openai/v1", Models: []string{id}, APIKey: "synthetic-" + account}))
	}
	// When two conversations alternate accounts, each request retains its own credentials and session.
	for _, tc := range []struct{ account, session string }{{"first", "one"}, {"second", "two"}, {"first", "three"}, {"first", ""}, {"fixed", "four"}} {
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			key := r.Header.Get("x-goog-api-key")
			path := "/inference/go/google/v1beta/models/" + id + ":streamGenerateContent?alt=sse"
			if tc.account == "fixed" {
				key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				path = "/inference/go/openai/v1/chat/completions"
			}
			if r.URL.RequestURI() != path || key != "synthetic-"+tc.account || r.Header.Get("x-opencode-session") != tc.session {
				t.Errorf("wrong target, account or session for %s", tc.account)
			}
			return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(`{"error":{"code":400,"message":"synthetic failure"}}`))}, nil
		})}
		result := models.CompleteSimple(t.Context(), models.GetModel(tc.account, id), ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("local")}}}, ai.StreamOptions{SessionID: tc.session, Fetch: client})
		// Then numeric Google error codes do not hide the service message.
		if result.FailureResponse == nil || result.FailureResponse.Status != http.StatusBadRequest || !strings.Contains(result.ErrorMessage, "synthetic failure") {
			t.Errorf("%s: %s", tc.account, result.ErrorMessage)
		}
	}
}

func TestUserGoogleCatalogRoutes(t *testing.T) {
	t.Parallel()
	// Given the chat models in the Pi 1.12 Google and OpenCode catalogs.
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	const shared = "gemini-3.5-flash gemini-3.5-flash-lite gemini-3.6-flash gemini-3.7-flash gemini-3.8-flash gemini-4-argon gemini-4-carbon gemini-4-hydrogen gemini-4-neon gemini-helium"
	const studio = "deep-research-max-preview-04-2026 deep-research-preview-04-2026 gemini-2.5-flash gemini-2.5-flash-lite gemini-2.5-pro gemini-3-flash-preview gemini-3.1-flash-lite gemini-3.1-pro-preview gemini-3.1-pro-preview-customtools gemini-flash-latest gemini-flash-lite-latest gemini-pro-latest gemini-robotics-er-2-preview gemma-4-26b-a4b-it gemma-4-31b-it"
	for _, tc := range []struct{ provider, base, ids string }{
		{"google", "https://generativelanguage.googleapis.com/v1beta", shared + " " + studio},
		{"opencode", "https://opencode.ai/inference/google/v1beta", shared},
		{"opencode-go", "https://opencode.ai/inference/go/google/v1beta", "gemini-4-argon"},
	} {
		for id := range strings.FieldsSeq(tc.ids) {
			// When the caller chooses an offline model by its wire ID.
			m, ok := c.Model(tc.provider, id)
			// Then the selection retains its identity and routes to the provider's Google endpoint.
			if !ok || m.ID != id || m.ProviderMeta.API != ai.APIGoogleGenerativeAI || m.ProviderMeta.BaseURL != tc.base || !m.ProviderMeta.Reasoning || !m.Capabilities.SupportsImages {
				t.Errorf("%s/%s: %+v", tc.provider, id, m)
			}
		}
	}
}

func TestUserGoogleReplaysTextSignatureOnlyOnOriginalModel(t *testing.T) {
	t.Parallel()
	// Given a signed reply restored from a persisted transcript.
	raw, err := json.Marshal(ai.AssistantMessage{Provider: "first", Model: "gemini-4-argon", API: ai.APIGoogleGenerativeAI, StopReason: ai.StopReasonStop, Content: []ai.AssistantContentBlock{ai.TextContent{Text: "prior", TextSignature: "ZGVm"}}})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := ai.DecodeMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	input := ai.NormalizeContext(ai.Context{Messages: []ai.Message{prior, ai.UserMessage{Content: ai.UserText("continue")}}})
	for _, tc := range []struct{ account, id, want string }{
		{"first", "gemini-4-argon", "ZGVm"},
		{"second", "gemini-4-argon", ""},
		{"first", "gemini-4-carbon", ""},
	} {
		// When a conversation continues on the same model or switches account or model.
		m := &ai.Model{ID: tc.id, ProviderMeta: ai.ProviderMetadata{ProviderID: tc.account, BaseURL: "https://local.invalid/v1beta", API: ai.APIGoogleGenerativeAI}}
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var request struct {
				Contents []struct {
					Parts []struct {
						Text      string `json:"text"`
						Signature string `json:"thoughtSignature"`
					} `json:"parts"`
				} `json:"contents"`
			}
			if err := json.UnmarshalRead(r.Body, &request); err != nil {
				return nil, err
			}
			// Then the text survives everywhere and only the original model gets its signature.
			if len(request.Contents) != 2 || len(request.Contents[0].Parts) != 1 || request.Contents[0].Parts[0].Text != "prior" || request.Contents[0].Parts[0].Signature != tc.want {
				t.Errorf("%s/%s unexpected replay: %+v", tc.account, tc.id, request)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"))}, nil
		})}
		stream, err := ai.StreamProvider(t.Context(), m, input, ai.StreamOptions{APIKey: "synthetic", Fetch: client})
		if err != nil {
			t.Fatal(err)
		}
		if got := stream.Result(); got.StopReason != ai.StopReasonStop {
			t.Fatal(got.ErrorMessage)
		}
	}
}

func TestUserGoogleRequiresStrictToolsBeforeSending(t *testing.T) {
	t.Parallel()
	// Given a valid strict tool followed by one that cannot be made strict.
	const tools = `[{"name":"first","parameters":{"type":"object"},"constrainedSampling":{"type":"json_schema","strict":"prefer"}},{"name":"second","parameters":{"type":"object","additionalProperties":true},"constrainedSampling":{"type":"json_schema","strict":"require"}}]`
	var schema []ai.ToolSchema
	if err := json.Unmarshal([]byte(tools), &schema); err != nil {
		t.Fatal(err)
	}
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	m, ok := c.Model("google", "gemini-4-argon")
	if !ok {
		t.Fatal("missing model")
	}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("invalid required tool reached provider")
		return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
	})}
	// When tool selection is disabled, all tool declarations still need validation.
	input := ai.NormalizeContext(ai.Context{Tools: schema, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}})
	stream, err := ai.StreamProvider(t.Context(), m, input, ai.StreamOptions{Fetch: client, APIKey: "synthetic", ToolChoice: "none"})
	if err == nil {
		t.Fatalf("expected validation failure, got %s", stream.Result().ErrorMessage)
	}
	// Then the error identifies the incompatible tool.
	if !strings.Contains(err.Error(), "second") || !strings.Contains(err.Error(), "additionalProperties") {
		t.Fatal(err)
	}
}

func TestUserControlsGoogleGeneration(t *testing.T) {
	t.Parallel()
	// Given a configured Google account and a budget-based model.
	catalog := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	models := ai.CreateModels()
	t.Cleanup(models.Close)
	models.SetProvider(catalog.Provider(ai.ProviderConfig{ID: "local", DirectoryID: "google", API: ai.APIGoogleGenerativeAI, BaseURL: "https://provider.invalid", APIKey: "synthetic", Models: []string{"gemini-2.5-flash"}}))
	m := models.GetModel("local", "gemini-2.5-flash")
	input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
	for _, tc := range []struct {
		name     string
		simple   bool
		thinking *ai.GoogleThinking
		want     string
	}{
		{"omit", false, nil, `{"temperature":0}`},
		{"level wins", false, &ai.GoogleThinking{Enabled: true, Level: "HIGH", BudgetTokens: new(7)}, `{"temperature":0,"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"HIGH"}}`},
		{"dynamic", false, &ai.GoogleThinking{Enabled: true, BudgetTokens: new(-1)}, `{"temperature":0,"thinkingConfig":{"includeThoughts":true,"thinkingBudget":-1}}`},
		{"explicit zero", true, nil, `{"temperature":0,"maxOutputTokens":0,"thinkingConfig":{"includeThoughts":true,"thinkingBudget":0}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var want ai.JSONObject
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			var events int
			o := ai.StreamOptions{Temperature: new(0.0), MaxTokensSet: tc.simple, Thinking: "low", ThinkingBudgets: map[ai.ThinkingLevel]int{"low": 0},
				OnProviderStreamEvent: func(_ context.Context, event ai.JSONObject, _ *ai.Model) error {
					if event["candidates"] != nil {
						events++
					}
					return nil
				},
				Fetch: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					var body ai.JSONObject
					if err := json.UnmarshalRead(r.Body, &body); err != nil {
						return nil, err
					}
					if !reflect.DeepEqual(body["generationConfig"], want) || body["toolConfig"] != nil {
						t.Errorf("unexpected request %v", body)
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}\n\n"))}, nil
				})}, ToolChoice: "any"}
			// When using native options or the simplified reasoning preset.
			var stream *ai.AssistantMessageEventStream
			if tc.simple {
				stream = models.StreamSimple(t.Context(), m, input, o)
			} else {
				stream = models.StreamGoogle(t.Context(), m, input, ai.GoogleOptions{StreamOptions: o, Thinking: tc.thinking})
			}
			// Then the request preserves explicit zeros and only the simplified call derives a budget.
			if got := stream.Result(); got.StopReason != ai.StopReasonStop || events != 1 {
				t.Fatalf("%s, events %d", got.ErrorMessage, events)
			}
		})
	}
}

func TestUserMixesGoogleToolPolicies(t *testing.T) {
	t.Parallel()
	// Given a model with explicit strict support and a nested schema shared with a plain tool.
	m := &ai.Model{ID: "gemini-2.5-flash", ProviderMeta: ai.ProviderMetadata{ProviderID: "local", BaseURL: "https://provider.invalid", API: ai.APIGoogleGenerativeAI}}
	m.Capabilities.Google.SupportsStrictMode = new(true)
	params := ai.JSONObject{"type": "object", "properties": ai.JSONObject{"notes": ai.JSONObject{"type": "array", "items": ai.JSONObject{"type": "string"}}}}
	tools := []ai.ToolSchema{
		{Name: "strict", Parameters: params, ConstrainedSampling: ai.ConstrainedSampling{Type: "json_schema", Strict: "require"}},
		{Name: "plain", Parameters: params},
		{Name: "fallback", Parameters: ai.JSONObject{"type": "object", "additionalProperties": true}, ConstrainedSampling: ai.ConstrainedSampling{Type: "json_schema", Strict: "prefer"}},
	}
	input := ai.NormalizeContext(ai.Context{Tools: tools, Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}})
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Tools []struct {
				Declarations []struct {
					Schema ai.JSONObject `json:"parametersJsonSchema"`
				} `json:"functionDeclarations"`
			} `json:"tools"`
			Config ai.JSONObject `json:"toolConfig"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil {
			return nil, err
		}
		if len(body.Tools) != 1 || len(body.Tools[0].Declarations) != 3 {
			return nil, fmt.Errorf("missing tool declarations")
		}
		got := body.Tools[0].Declarations
		var want ai.JSONObject
		if err := json.Unmarshal([]byte(`{"type":"object","required":["notes"],"additionalProperties":false,"properties":{"notes":{"anyOf":[{"type":"array","items":{"type":"string"}},{"type":"null"}]}}}`), &want); err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(got[0].Schema, want) || !reflect.DeepEqual(got[1].Schema, params) || !reflect.DeepEqual(got[2].Schema, tools[2].Parameters) || !reflect.DeepEqual(body.Config["functionCallingConfig"], ai.JSONObject{"mode": "VALIDATED"}) {
			t.Errorf("unexpected declarations %+v", body)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"))}, nil
	})}
	// When automatic tool choice encounters one supported strict declaration.
	stream, err := ai.StreamProvider(t.Context(), m, input, ai.StreamOptions{APIKey: "synthetic", Fetch: client, ToolChoice: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	// Then only that declaration changes and the caller can reuse the original schema.
	if got := stream.Result(); got.StopReason != ai.StopReasonStop || params["required"] != nil {
		t.Fatalf("%s, schema %v", got.ErrorMessage, params)
	}
}

func TestUserControlsGoogleOutputLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		window, modelLimit int
		native, explicit   bool
		want               *int
	}{
		{"unknown window explicit zero", 0, 64, false, true, new(1)},
		{"negative window omitted zero default", -1, 0, false, false, new(1)},
		{"unknown window positive default", 0, 64, false, false, new(64)},
		{"known window explicit zero", 8192, 64, false, true, new(0)},
		{"native explicit zero", 0, 64, true, true, new(0)},
		{"native omitted", 0, 64, true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a custom Google model with its own advertised limits.
			models := ai.CreateModels()
			t.Cleanup(models.Close)
			models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
				ID: "local", BaseURL: "https://provider.invalid", API: ai.StreamProvider,
				Models: []*ai.Model{{ID: "custom", ProviderMeta: ai.ProviderMetadata{API: ai.APIGoogleGenerativeAI, Reasoning: true},
					Capabilities: ai.ModelCapabilities{ContextWindow: tc.window, MaxOutputTokens: tc.modelLimit}}},
			}))
			m := models.GetModel("local", "custom")
			input := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("go")}}}
			var body struct {
				Config ai.JSONObject `json:"generationConfig"`
			}
			o := ai.StreamOptions{APIKey: "synthetic", MaxTokensSet: tc.explicit, Temperature: new(0.0),
				Thinking: "low", ThinkingBudgets: map[ai.ThinkingLevel]int{"low": 0},
				Fetch: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if err := json.UnmarshalRead(r.Body, &body); err != nil {
						return nil, err
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"))}, nil
				})}}
			// When the caller omits the limit or explicitly sets it to zero.
			var stream *ai.AssistantMessageEventStream
			if tc.native {
				stream = models.StreamGoogle(t.Context(), m, input, ai.GoogleOptions{StreamOptions: o, Thinking: &ai.GoogleThinking{Enabled: true, BudgetTokens: new(0)}})
			} else {
				stream = models.StreamSimple(t.Context(), m, input, o)
			}
			if got := stream.Result(); got.StopReason != ai.StopReasonStop {
				t.Fatal(got.ErrorMessage)
			}
			// Then only the simplified call with an unknown window applies a floor.
			want := ai.JSONObject{"temperature": 0.0, "thinkingConfig": ai.JSONObject{"includeThoughts": true, "thinkingBudget": 0.0}}
			if tc.want != nil {
				want["maxOutputTokens"] = float64(*tc.want)
			}
			if !reflect.DeepEqual(body.Config, want) {
				t.Fatalf("generationConfig = %v, want %v", body.Config, want)
			}
		})
	}
}
