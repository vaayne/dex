package ai_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserOfflineCatalogStreamsTwoProviders(t *testing.T) {
	t.Parallel()
	// Given a local catalog and no provider credentials.
	catalog := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	models := ai.CreateModels()
	defer models.Close()
	for _, tc := range []struct {
		provider, path, header, key string
		events                      []string
	}{
		{"anthropic", "/v1/messages", "x-api-key", "local-a", []string{
			`{"type":"message_start","message":{"id":"a","usage":{"input_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			`{"type":"message_stop"}`}},
		{"groq", "/v1/chat/completions", "Authorization", "Bearer local-b", []string{
			`{"choices":[{"index":0,"delta":{"content":"ok"}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`, "[DONE]"}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			ids := slices.Sorted(maps.Keys(catalog.Models(tc.provider)))
			if len(ids) == 0 {
				t.Fatal("empty offline directory")
			}
			model, ok := catalog.Model(tc.provider, ids[0])
			if !ok || model.Capabilities.ContextWindow <= 0 || model.ProviderMeta.BaseURL == "" {
				t.Fatalf("catalog model = %+v", model)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model  string `json:"model"`
					Stream bool   `json:"stream"`
				}
				if err := json.UnmarshalRead(r.Body, &body); err != nil || r.Method != http.MethodPost || r.URL.Path != tc.path || r.Header.Get(tc.header) != tc.key || body.Model != ids[0] || !body.Stream {
					t.Errorf("unexpected request %s %s %+v, %v", r.Method, r.URL.Path, body, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, event := range tc.events {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
					w.(http.Flusher).Flush()
				}
			}))
			defer server.Close()
			// When the caller redirects the selected model to a local receiver.
			model.ProviderMeta.BaseURL = server.URL + "/v1"
			models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{ID: tc.provider, API: ai.StreamProvider, Models: []*ai.Model{model}}))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			request := ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("ping")}}}
			stream := models.StreamSimple(ctx, models.GetModel(tc.provider, ids[0]), request,
				ai.StreamOptions{APIKey: strings.TrimPrefix(tc.key, "Bearer ")})
			// Then the stream emits text and completes with the same content.
			delta := false
			for event := range stream.Events(ctx) {
				delta = delta || event.Type == ai.EventTextDelta
			}
			res, err := stream.ResultContext(ctx)
			if err != nil || !delta || res.StopReason != ai.StopReasonStop || len(res.Content) != 1 {
				t.Fatalf("delta=%v result=%+v err=%v", delta, res, err)
			}
			if text, ok := res.Content[0].(ai.TextContent); !ok || text.Text != "ok" {
				t.Fatalf("stream content = %+v", res.Content)
			}
		})
	}
}

func TestUserCatalogCacheAndOverrides(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, `{"example":{"api":"https://example.invalid","npm":"@ai-sdk/openai-compatible","models":{"sample-chat":{"limit":{"context":4096,"output":512},"tool_call":false,"reasoning":true,"reasoning_options":[{"type":"effort","values":["none","high"]}]}}}}`)
	}))
	defer server.Close()
	opts := ai.CatalogOptions{CachePath: filepath.Join(t.TempDir(), "cache", "catalog.json"), SourceURL: server.URL}
	catalog := ai.NewCatalog(ai.CatalogOptions{SourceURL: server.URL, Offline: true})
	if catalog.SyncIfStale(t.Context()) || calls.Load() != 0 {
		t.Fatal("offline catalog contacted source")
	}
	catalog = ai.NewCatalog(opts)
	if len(catalog.Directory()) != 0 || !catalog.SyncIfStale(t.Context()) || catalog.SyncIfStale(t.Context()) {
		t.Fatal("expected one explicit refresh")
	}
	opts.Offline = true
	catalog = ai.NewCatalog(opts)
	m, ok := catalog.Model("example", "sample-chat")
	if !ok || m.Capabilities.ContextWindow != 4096 || m.Capabilities.SupportsToolUse || m.ProviderMeta.API != ai.APIOpenAICompletions {
		t.Fatalf("cached model = %+v", m)
	}
	*m.ThinkingLevelMap[ai.ThinkingOff] = "changed"
	cfg := ai.ModelOptions{
		ProviderID: "second", DirectoryID: "example", API: ai.APIOpenAIResponses,
		BaseURL: "https://second.invalid", Upstream: &ai.UpstreamModel{ContextWindow: new(8192)},
	}
	m, ok = catalog.ResolveModel("sample-chat", cfg)
	if !ok || *m.ThinkingLevelMap[ai.ThinkingOff] != "none" || m.ProviderID() != "second" || m.ProviderMeta.API != cfg.API || m.ProviderMeta.BaseURL != cfg.BaseURL || m.Capabilities.ContextWindow != 8192 || m.Capabilities.MaxOutputTokens != 512 {
		t.Fatalf("upstream = %+v", m)
	}
	cfg.Override = &ai.ModelConfig{ContextWindow: 2048, MaxOutputTokens: 128, Input: []string{"image"}}
	m, _ = catalog.ResolveModel("sample-chat", cfg)
	if m.Capabilities.ContextWindow != 2048 || m.Capabilities.MaxOutputTokens != 128 || m.ProviderMeta.Reasoning || !m.Capabilities.SupportsImages || m.ThinkingLevelMap != nil {
		t.Fatalf("override = %+v", m)
	}
	m, ok = catalog.ResolveModel("sample-chat", ai.ModelOptions{ProviderID: "third", DirectoryID: "missing"})
	if ok || m.Capabilities.ContextWindow != ai.DefaultCustomContextWindow || !m.Capabilities.SupportsToolUse {
		t.Fatalf("unknown directory inherited another provider's capabilities: %+v", m)
	}
	if catalog.SyncIfStale(t.Context()) || calls.Load() != 1 {
		t.Fatalf("requests = %d", calls.Load())
	}
}

func ExampleNewCatalog() {
	catalog := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	models := ai.CreateModels()
	defer models.Close()
	for _, provider := range []string{"anthropic", "groq"} {
		ids := slices.Sorted(maps.Keys(catalog.Models(provider)))
		if len(ids) == 0 {
			continue
		}
		model, ok := catalog.Model(provider, ids[0])
		if !ok {
			continue
		}
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: provider, API: ai.StreamProvider, Models: []*ai.Model{model},
		}))
		fmt.Println(models.GetModel(provider, ids[0]).ProviderMeta.API)
	}
	// Output:
	// anthropic-messages
	// openai-completions
}
