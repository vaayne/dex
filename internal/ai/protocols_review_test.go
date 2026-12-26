package ai_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/smithy-go/eventstream"
	"github.com/vaayne/dex/internal/ai"
)

func TestBuiltinCatalogIncludesLegacyOpenAIGPT54(t *testing.T) {
	t.Parallel()
	models := ai.BuiltinModels(ai.CreateModelsOptions{})
	defer models.Close()

	model := models.GetModel("openai", "gpt-5.4")
	if model == nil {
		t.Fatal("expected built-in openai/gpt-5.4 model to exist")
	}
	if model.ProviderMeta.API != ai.APIOpenAIResponses {
		t.Fatalf("api = %q, want %q", model.ProviderMeta.API, ai.APIOpenAIResponses)
	}
	if !model.ProviderMeta.Reasoning {
		t.Fatal("expected openai/gpt-5.4 to support reasoning")
	}
	if model.Capabilities.ContextWindow != 272000 {
		t.Fatalf("contextWindow = %d, want 272000", model.Capabilities.ContextWindow)
	}

	checks := []struct {
		provider string
		id       string
		wantAPI  ai.API
	}{
		{"openai", "gpt-5.4", ai.APIOpenAIResponses},
		{"anthropic", "claude-sonnet-4-6", ai.APIAnthropicMessages},
		{"amazon-bedrock", "us.anthropic.claude-sonnet-4-6", ai.APIBedrockConverseStream},
		{"deepseek", "deepseek-flash", ai.APIOpenAICompletions},
	}
	for _, tc := range checks {
		m := models.GetModel(tc.provider, tc.id)
		if m == nil {
			t.Fatalf("missing built-in model %s/%s", tc.provider, tc.id)
		}
		if m.ProviderMeta.API != tc.wantAPI {
			t.Fatalf("%s/%s api = %q, want %q", tc.provider, tc.id, m.ProviderMeta.API, tc.wantAPI)
		}
	}
	var hasAnthropic, hasCompletions bool
	for _, m := range ai.GetBuiltinModels("openrouter") {
		if m.ProviderMeta.API == ai.APIAnthropicMessages {
			hasAnthropic = true
		}
		if m.ProviderMeta.API == ai.APIOpenAICompletions {
			hasCompletions = true
		}
	}
	if !hasAnthropic || !hasCompletions {
		t.Fatalf("openrouter multi-protocol routing: anthropic=%v completions=%v", hasAnthropic, hasCompletions)
	}
}

func TestThinkingMappingAcrossProtocols(t *testing.T) {
	t.Parallel()

	captureBody := func(t *testing.T, handler func(w http.ResponseWriter, body map[string]any)) (*httptest.Server, func() []map[string]any) {
		t.Helper()
		var mu sync.Mutex
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read request body: %v", err)
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Errorf("unmarshal body: %v", err)
				return
			}
			mu.Lock()
			bodies = append(bodies, decoded)
			mu.Unlock()
			handler(w, decoded)
		}))
		t.Cleanup(srv.Close)
		return srv, func() []map[string]any {
			mu.Lock()
			defer mu.Unlock()
			return append([]map[string]any(nil), bodies...)
		}
	}

	transcript := ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}},
	}

	t.Run("openai-responses", func(t *testing.T) {
		srv, getBodies := captureBody(t, func(w http.ResponseWriter, _ map[string]any) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}]}}\n\n")
		})
		models := ai.CreateModels()
		defer models.Close()
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: "oai", BaseURL: srv.URL, API: ai.OpenAIResponsesAPI(),
			Models: []*ai.Model{{ID: "gpt-5.4", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAIResponses, Reasoning: true}}},
		}))
		m := models.GetModel("oai", "gpt-5.4")
		for _, level := range []ai.ModelThinkingLevel{ai.ThinkingOff, ai.ThinkingHigh} {
			res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Thinking: level.ReasoningOption()}).Result()
			if res == nil || res.StopReason == ai.StopReasonError {
				t.Fatalf("level=%s: %+v", level, res)
			}
		}
		bodies := getBodies()
		if len(bodies) != 2 {
			t.Fatalf("requests = %d, want 2", len(bodies))
		}
		if _, exists := bodies[0]["reasoning"]; exists {
			t.Fatalf("off sent reasoning: %#v", bodies[0]["reasoning"])
		}
		reasoning, ok := bodies[1]["reasoning"].(map[string]any)
		if !ok || reasoning["effort"] != "high" {
			t.Fatalf("high reasoning = %#v", bodies[1]["reasoning"])
		}
	})

	t.Run("openai-completions", func(t *testing.T) {
		srv, getBodies := captureBody(t, func(w http.ResponseWriter, _ map[string]any) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		})
		models := ai.CreateModels()
		defer models.Close()
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: "comp", BaseURL: srv.URL, API: ai.OpenAICompletionsAPI(),
			Models: []*ai.Model{{ID: "r1", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAICompletions, Reasoning: true}}},
		}))
		m := models.GetModel("comp", "r1")
		for _, level := range []ai.ModelThinkingLevel{ai.ThinkingOff, ai.ThinkingHigh} {
			res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Thinking: level.ReasoningOption()}).Result()
			if res == nil || res.StopReason == ai.StopReasonError {
				t.Fatalf("level=%s: %+v", level, res)
			}
		}
		bodies := getBodies()
		if _, exists := bodies[0]["reasoning_effort"]; exists {
			t.Fatalf("off sent reasoning_effort: %#v", bodies[0]["reasoning_effort"])
		}
		if bodies[1]["reasoning_effort"] != "high" {
			t.Fatalf("high reasoning_effort = %#v", bodies[1]["reasoning_effort"])
		}
	})

	t.Run("anthropic-messages", func(t *testing.T) {
		srv, getBodies := captureBody(t, func(w http.ResponseWriter, _ map[string]any) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"model\":\"claude\",\"usage\":{\"input_tokens\":1}}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
		})
		models := ai.CreateModels()
		defer models.Close()
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: "ant", BaseURL: srv.URL, API: ai.AnthropicMessagesAPI(),
			Models: []*ai.Model{{
				ID:           "claude-sonnet-4-6",
				ProviderMeta: ai.ProviderMetadata{API: ai.APIAnthropicMessages, Reasoning: true},
				Capabilities: ai.ModelCapabilities{MaxOutputTokens: 64000},
			}},
		}))
		m := models.GetModel("ant", "claude-sonnet-4-6")
		for _, level := range []ai.ModelThinkingLevel{ai.ThinkingOff, ai.ThinkingHigh} {
			res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Thinking: level.ReasoningOption()}).Result()
			if res == nil || res.StopReason == ai.StopReasonError {
				t.Fatalf("level=%s: %+v", level, res)
			}
		}
		bodies := getBodies()
		if _, exists := bodies[0]["thinking"]; exists {
			t.Fatalf("off sent thinking: %#v", bodies[0]["thinking"])
		}
		thinking, ok := bodies[1]["thinking"].(map[string]any)
		if !ok || thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(24000) {
			t.Fatalf("high thinking = %#v", bodies[1]["thinking"])
		}
	})

	t.Run("bedrock-converse-stream", func(t *testing.T) {
		srv, getBodies := captureBody(t, func(w http.ResponseWriter, _ map[string]any) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			var buf bytes.Buffer
			enc := eventstream.NewEncoder()
			_ = enc.Encode(&buf, eventstream.Message{
				Headers: eventstream.Headers{
					{Name: ":message-type", Value: eventstream.StringValue("event")},
					{Name: ":event-type", Value: eventstream.StringValue("messageStop")},
				},
				Payload: []byte(`{"stopReason":"end_turn"}`),
			})
			_, _ = w.Write(buf.Bytes())
		})
		models := ai.CreateModels()
		defer models.Close()
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: "bed", BaseURL: srv.URL, API: ai.BedrockConverseStreamAPI(),
			Models: []*ai.Model{{
				ID:           "us.anthropic.claude-sonnet-4-6",
				ProviderMeta: ai.ProviderMetadata{API: ai.APIBedrockConverseStream, Reasoning: true},
				Capabilities: ai.ModelCapabilities{MaxOutputTokens: 64000},
			}},
		}))
		m := models.GetModel("bed", "us.anthropic.claude-sonnet-4-6")
		for _, level := range []ai.ModelThinkingLevel{ai.ThinkingOff, ai.ThinkingHigh} {
			res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{
				Thinking: level.ReasoningOption(), BearerToken: "test-token",
			}).Result()
			if res == nil || res.StopReason == ai.StopReasonError {
				t.Fatalf("level=%s: %+v", level, res)
			}
		}
		bodies := getBodies()
		if _, exists := bodies[0]["additionalModelRequestFields"]; exists {
			t.Fatalf("off sent additionalModelRequestFields: %#v", bodies[0]["additionalModelRequestFields"])
		}
		fields, ok := bodies[1]["additionalModelRequestFields"].(map[string]any)
		if !ok {
			t.Fatalf("high missing additionalModelRequestFields: %#v", bodies[1])
		}
		thinking, ok := fields["thinking"].(map[string]any)
		if !ok || thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(24000) {
			t.Fatalf("high bedrock thinking = %#v", fields["thinking"])
		}
	})
}

func TestOpenAIResponsesPreservesImageToolResult(t *testing.T) {
	t.Parallel()
	pngData := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r2\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"saw png\"}]}]}}\n\n")
	}))
	defer srv.Close()

	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "oai", BaseURL: srv.URL, API: ai.OpenAIResponsesAPI(),
		Models: []*ai.Model{{ID: "gpt-5.4", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAIResponses}}},
	}))
	m := models.GetModel("oai", "gpt-5.4")
	transcript := ai.Context{
		Messages: []ai.Message{
			ai.UserMessage{Content: ai.UserText("read the png")},
			ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{ID: "call_img_1", Name: "read", Arguments: map[string]any{"path": "a.png"}}}, StopReason: ai.StopReasonToolUse},
			ai.ToolResultMessage{ToolCallID: "call_img_1", ToolName: "read", Content: []ai.ToolResultMessageContent{ai.ImageContent{MimeType: "image/png", Data: pngData}}},
		},
	}
	res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{}).Result()
	if res == nil || res.StopReason == ai.StopReasonError {
		t.Fatalf("stream failed: %+v", res)
	}
	inputs, _ := gotBody["input"].([]any)
	var found map[string]any
	for _, item := range inputs {
		obj, _ := item.(map[string]any)
		if obj["type"] == "function_call_output" {
			found = obj
		}
	}
	if found == nil {
		t.Fatalf("missing function_call_output in %#v", inputs)
	}
	if found["call_id"] != "call_img_1" {
		t.Fatalf("call_id = %#v, want call_img_1", found["call_id"])
	}
	blocks, ok := found["output"].([]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("output blocks = %#v", found["output"])
	}
	imgBlock, _ := blocks[0].(map[string]any)
	wantURL := "data:image/png;base64," + pngData
	if imgBlock["type"] != "input_image" || imgBlock["image_url"] != wantURL {
		t.Fatalf("image block = %#v, want url %q", imgBlock, wantURL)
	}
}
