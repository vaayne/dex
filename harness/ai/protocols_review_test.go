package ai_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aws/smithy-go/eventstream"
	"github.com/vaayne/dex/harness/ai"
)

func testProviders(options ai.CreateModelsOptions) *ai.Models {
	models := ai.CreateModels(options)
	ai.RegisterProviders(models, map[string][]string{
		"openai": {"gpt-5.4", "gpt-6.3-astra"}, "anthropic": {"claude-sonnet-4-6"}, "deepseek": {"deepseek-flash"},
		"azure": {"deepseek-v4-pro"}, "cloudflare-ai-gateway": {"gpt-5.4"},
		"amazon-bedrock": {"eu.anthropic.claude-sonnet-4-6", "us.anthropic.claude-sonnet-4-6", "openai.gpt-5.4", "global.moonshotai.kimi-k3.1", "us.amazon.nova-2-lite-v1:0", "openai.gpt-oss-120b-1:0"},
		"opencode":       {"gpt-6.3-astra"}, "openrouter": {"openai/gpt-6.3-astra", "openai/gpt-6.3-astra:batch", "anthropic/claude-sonnet-4-6", "anthropic/claude-sonnet-4-6:batch"},
		"together": {"deepseek-ai/DeepSeek-V4.1-Flash-1017-spot"}, "vercel-ai-gateway": {"openai/gpt-6.3-astra", "openai/gpt-6.3-astra-fast"},
	})
	return models
}
func TestExplicitIDsResolveLegacyOpenAIGPT54(t *testing.T) {
	t.Parallel()
	models := testProviders(ai.CreateModelsOptions{})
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
	checks := []struct {
		provider string
		id       string
		wantAPI  ai.API
	}{
		{"openai", "gpt-5.4", ai.APIOpenAIResponses},
		{"anthropic", "claude-sonnet-4-6", ai.APIAnthropicMessages},
		{"amazon-bedrock", "us.anthropic.claude-sonnet-4-6", ai.APIBedrockConverseStream},
		{"deepseek", "deepseek-flash", ai.APIOpenAICompletions},
		{"openrouter", "anthropic/claude-sonnet-4-6", ai.APIAnthropicMessages},
		{"openrouter", "anthropic/claude-sonnet-4-6:batch", ai.APIOpenAICompletions},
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newOfflineInterceptClient() (*http.Client, *atomic.Int32, func() (*http.Request, map[string]any)) {
	var calls atomic.Int32
	var mu sync.Mutex
	var lastReq *http.Request
	var lastBody map[string]any
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var decoded map[string]any
			_ = json.Unmarshal(raw, &decoded)
			mu.Lock()
			lastReq = r.Clone(r.Context())
			lastBody = decoded
			mu.Unlock()
			return nil, errors.New("offline intercept stop")
		}),
	}
	return client, &calls, func() (*http.Request, map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		return lastReq, lastBody
	}
}

func TestBuiltinDynamicEndpointsNeverLeakOrMisroute(t *testing.T) {
	t.Parallel()
	transcript := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("secret-marker")}}}

	t.Run("azure_unconfigured_rejects_with_zero_http", func(t *testing.T) {
		envMap := map[string]string{"AZURE_OPENAI_API_KEY": "fake-azure-key"}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("azure", "deepseek-v4-pro")
		if m == nil {
			t.Fatal("missing azure/deepseek-v4-pro")
		}
		client, calls, _ := newOfflineInterceptClient()
		res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Fetch: client}).Result()
		if res == nil || res.StopReason != ai.StopReasonError {
			t.Fatalf("expected error for unconfigured azure endpoint, got %+v", res)
		}
		if calls.Load() != 0 {
			t.Fatalf("HTTP transport called %d times for unconfigured azure endpoint, want 0", calls.Load())
		}
	})

	t.Run("azure_configured_uses_azure_host", func(t *testing.T) {
		envMap := map[string]string{
			"AZURE_OPENAI_API_KEY":       "fake-azure-key",
			"AZURE_OPENAI_RESOURCE_NAME": "corp-azure",
		}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("azure", "deepseek-v4-pro")
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		req, _ := getLast()
		if req.URL.String() != "https://corp-azure.openai.azure.com/openai/v1/chat/completions" {
			t.Fatalf("azure URL = %q", req.URL.String())
		}
	})

	t.Run("cloudflare_missing_placeholders_zero_http", func(t *testing.T) {
		envMap := map[string]string{"CLOUDFLARE_AI_GATEWAY_API_KEY": "fake-cf-key"}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("cloudflare-ai-gateway", "gpt-5.4")
		if m == nil {
			t.Fatal("missing cloudflare-ai-gateway/gpt-5.4")
		}
		client, calls, _ := newOfflineInterceptClient()
		res := models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Fetch: client}).Result()
		if res == nil || res.StopReason != ai.StopReasonError {
			t.Fatalf("expected error for unresolved cloudflare placeholders, got %+v", res)
		}
		if calls.Load() != 0 {
			t.Fatalf("HTTP calls = %d for unresolved cloudflare placeholders, want 0", calls.Load())
		}
	})

	t.Run("cloudflare_placeholders_resolved", func(t *testing.T) {
		envMap := map[string]string{
			"CLOUDFLARE_AI_GATEWAY_API_KEY": "fake-cf-key",
			"CLOUDFLARE_ACCOUNT_ID":         "acct-123",
			"CLOUDFLARE_GATEWAY_ID":         "gw-456",
		}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("cloudflare-ai-gateway", "gpt-5.4")
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		req, _ := getLast()
		gotURL := req.URL.String()
		if strings.Contains(gotURL, "{") || strings.Contains(gotURL, "%7B") {
			t.Fatalf("unresolved placeholder in URL: %q", gotURL)
		}
		if !strings.Contains(gotURL, "/acct-123/gw-456/") {
			t.Fatalf("expected resolved account/gateway in URL, got %q", gotURL)
		}
	})
}

func TestBuiltinBedrockRegionConsistencyAndCustomEndpoint(t *testing.T) {
	t.Parallel()
	transcript := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}

	t.Run("sigv4_host_matches_aws_region", func(t *testing.T) {
		envMap := map[string]string{
			"AWS_ACCESS_KEY_ID":     "AKIAFAKEACCESSKEY",
			"AWS_SECRET_ACCESS_KEY": "fakesecretkey",
			"AWS_REGION":            "us-west-2",
		}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("amazon-bedrock", "us.anthropic.claude-sonnet-4-6")
		if m == nil {
			t.Fatal("missing amazon-bedrock/us.anthropic.claude-sonnet-4-6")
		}
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		req, _ := getLast()
		if req.URL.Host != "bedrock-runtime.us-west-2.amazonaws.com" {
			t.Fatalf("host = %q, want bedrock-runtime.us-west-2.amazonaws.com", req.URL.Host)
		}
		if auth := req.Header.Get("Authorization"); !strings.Contains(auth, "/us-west-2/bedrock/aws4_request") {
			t.Fatalf("SigV4 scope mismatch: %q", auth)
		}
	})

	t.Run("eu_profile_default_region", func(t *testing.T) {
		env := map[string]string{"AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test"}
		models := testProviders(ai.CreateModelsOptions{AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := env[k]; return v, ok }}})
		defer models.Close()
		m := models.GetModel("amazon-bedrock", "eu.anthropic.claude-sonnet-4-6")
		client, _, last := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Fetch: client}).Result()
		req, _ := last()
		if req == nil || req.URL.Host != "bedrock-runtime.eu-central-1.amazonaws.com" || !strings.Contains(req.Header.Get("Authorization"), "/eu-central-1/bedrock/aws4_request") {
			t.Fatal("EU profile requires a matching endpoint and signing region")
		}
	})
	t.Run("explicit_region_with_bearer", func(t *testing.T) {
		envMap := map[string]string{"AWS_BEARER_TOKEN_BEDROCK": "fake-bearer"}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("amazon-bedrock", "us.anthropic.claude-sonnet-4-6")
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Region: "eu-central-1", Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		req, _ := getLast()
		if req.URL.Host != "bedrock-runtime.eu-central-1.amazonaws.com" {
			t.Fatalf("host = %q, want bedrock-runtime.eu-central-1.amazonaws.com", req.URL.Host)
		}
	})

	t.Run("explicit_custom_base_url_preserved", func(t *testing.T) {
		models := ai.CreateModels()
		defer models.Close()
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: "bed-custom", BaseURL: "https://bedrock-proxy.internal", API: ai.BedrockConverseStreamAPI(),
			Models: []*ai.Model{{ID: "us.anthropic.claude-sonnet-4-6", ProviderMeta: ai.ProviderMetadata{API: ai.APIBedrockConverseStream}}},
		}))
		m := models.GetModel("bed-custom", "us.anthropic.claude-sonnet-4-6")
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{BearerToken: "fake-bearer", Region: "us-west-2", Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		req, _ := getLast()
		if req.URL.Host != "bedrock-proxy.internal" {
			t.Fatalf("custom host = %q, want bedrock-proxy.internal", req.URL.Host)
		}
	})
}

func TestExplicitIDsResolveLegacy7Models(t *testing.T) {
	t.Parallel()
	models := testProviders(ai.CreateModelsOptions{})
	defer models.Close()
	want := []struct {
		provider string
		id       string
		api      ai.API
	}{
		{"openai", "gpt-6.3-astra", ai.APIOpenAIResponses},
		{"opencode", "gpt-6.3-astra", ai.APIOpenAIResponses},
		{"openrouter", "openai/gpt-6.3-astra", ai.APIOpenAICompletions},
		{"openrouter", "openai/gpt-6.3-astra:batch", ai.APIOpenAICompletions},
		{"together", "deepseek-ai/DeepSeek-V4.1-Flash-1017-spot", ai.APIOpenAICompletions},
		{"vercel-ai-gateway", "openai/gpt-6.3-astra", ai.APIAnthropicMessages},
		{"vercel-ai-gateway", "openai/gpt-6.3-astra-fast", ai.APIAnthropicMessages},
	}
	for _, tc := range want {
		m := models.GetModel(tc.provider, tc.id)
		if m == nil {
			t.Fatalf("missing legacy model %s/%s", tc.provider, tc.id)
		}
		if m.ProviderMeta.API != tc.api {
			t.Fatalf("%s/%s api = %q, want %q", tc.provider, tc.id, m.ProviderMeta.API, tc.api)
		}
	}
}

func TestBuiltinModelThinkingLevelMappingOffline(t *testing.T) {
	t.Parallel()
	transcript := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}

	t.Run("openai_gpt54_off_sends_none", func(t *testing.T) {
		envMap := map[string]string{"OPENAI_API_KEY": "fake-key"}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("openai", "gpt-5.4")
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Thinking: ai.ThinkingLevel(ai.ThinkingOff), Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		_, body := getLast()
		reasoning, ok := body["reasoning"].(map[string]any)
		if !ok || reasoning["effort"] != "none" {
			t.Fatalf("openai/gpt-5.4 off reasoning = %#v, want effort=none", body["reasoning"])
		}
	})

	t.Run("bedrock_openai_gpt54_high_uses_reasoning_effort", func(t *testing.T) {
		envMap := map[string]string{"AWS_BEARER_TOKEN_BEDROCK": "fake-bearer", "AWS_REGION": "us-west-2"}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("amazon-bedrock", "openai.gpt-5.4")
		if m == nil {
			t.Fatal("missing amazon-bedrock/openai.gpt-5.4")
		}
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Thinking: ai.ThinkingLevelHigh, Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		_, body := getLast()
		fields, ok := body["additionalModelRequestFields"].(map[string]any)
		if !ok {
			t.Fatalf("missing additionalModelRequestFields: %#v", body)
		}
		if _, hasClaudeThinking := fields["thinking"]; hasClaudeThinking {
			t.Fatalf("bedrock openai.gpt-5.4 must not send Claude thinking field: %#v", fields)
		}
		reasoning, ok := fields["reasoning"].(map[string]any)
		if !ok || reasoning["effort"] != "high" {
			t.Fatalf("bedrock openai.gpt-5.4 reasoning = %#v, want effort=high", fields["reasoning"])
		}
	})

	t.Run("bedrock_claude_high_uses_thinking_budget", func(t *testing.T) {
		envMap := map[string]string{"AWS_BEARER_TOKEN_BEDROCK": "fake-bearer", "AWS_REGION": "us-west-2"}
		models := testProviders(ai.CreateModelsOptions{
			AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
		})
		defer models.Close()
		m := models.GetModel("amazon-bedrock", "us.anthropic.claude-sonnet-4-6")
		client, calls, getLast := newOfflineInterceptClient()
		_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{Thinking: ai.ThinkingLevelHigh, Fetch: client}).Result()
		if calls.Load() != 1 {
			t.Fatalf("HTTP calls = %d, want 1", calls.Load())
		}
		_, body := getLast()
		fields, _ := body["additionalModelRequestFields"].(map[string]any)
		thinking, ok := fields["thinking"].(map[string]any)
		if !ok || thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(24000) {
			t.Fatalf("bedrock claude thinking = %#v", fields)
		}
	})
}

func TestBedrockAdditionalModelRequestFieldsTableDriven(t *testing.T) {
	t.Parallel()
	transcript := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}}}
	envMap := map[string]string{"AWS_BEARER_TOKEN_BEDROCK": "fake-bearer", "AWS_REGION": "us-west-2"}
	models := testProviders(ai.CreateModelsOptions{
		AuthContext: &ai.AuthContext{Env: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok }},
	})
	defer models.Close()

	tests := []struct {
		name     string
		modelID  string
		thinking ai.ThinkingLevel
		want     map[string]any // nil means additionalModelRequestFields must be omitted
	}{
		{
			name:     "openai_gpt54_minimal_maps_to_low",
			modelID:  "openai.gpt-5.4",
			thinking: ai.ThinkingLevelMinimal,
			want:     map[string]any{"reasoning": map[string]any{"effort": "low"}},
		},
		{
			name:     "kimi_k31_off_sends_flat_none",
			modelID:  "global.moonshotai.kimi-k3.1",
			thinking: ai.ThinkingLevel(ai.ThinkingOff),
			want:     map[string]any{"reasoning_effort": "none"},
		},
		{
			name:     "kimi_k31_high_sends_flat_high",
			modelID:  "global.moonshotai.kimi-k3.1",
			thinking: ai.ThinkingLevelHigh,
			want:     map[string]any{"reasoning_effort": "high"},
		},
		{
			name:     "nova_2_lite_high_omits_field",
			modelID:  "us.amazon.nova-2-lite-v1:0",
			thinking: ai.ThinkingLevelHigh,
			want:     nil,
		},
		{
			name:     "claude_sonnet_high_keeps_thinking_budget",
			modelID:  "us.anthropic.claude-sonnet-4-6",
			thinking: ai.ThinkingLevelHigh,
			want:     map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(24000)}},
		},
		{
			name:     "gpt_oss_high_keeps_flat_reasoning_effort",
			modelID:  "openai.gpt-oss-120b-1:0",
			thinking: ai.ThinkingLevelHigh,
			want:     map[string]any{"reasoning_effort": "high"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := models.GetModel("amazon-bedrock", tc.modelID)
			if m == nil {
				t.Fatalf("missing amazon-bedrock/%s", tc.modelID)
			}
			client, calls, getLast := newOfflineInterceptClient()
			_ = models.StreamSimple(t.Context(), m, transcript, ai.StreamOptions{
				Thinking: tc.thinking,
				Fetch:    client,
			}).Result()
			if calls.Load() != 1 {
				t.Fatalf("HTTP calls = %d, want 1", calls.Load())
			}
			_, body := getLast()
			gotRaw, exists := body["additionalModelRequestFields"]
			if tc.want == nil {
				if exists {
					t.Fatalf("additionalModelRequestFields = %#v, want omitted", gotRaw)
				}
				return
			}
			if !exists {
				t.Fatalf("additionalModelRequestFields omitted, want %#v", tc.want)
			}
			got, ok := gotRaw.(map[string]any)
			if !ok {
				t.Fatalf("additionalModelRequestFields type = %T, want map[string]any", gotRaw)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("additionalModelRequestFields = %#v, want exact %#v", got, tc.want)
			}
		})
	}
}
