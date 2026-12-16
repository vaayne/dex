package engine

import (
	"compress/gzip"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestUserCustomModelCapabilitiesAutoCompleteAndOverride(t *testing.T) {
	t.Parallel()
	// Given a fake models.dev endpoint serving gzipped JSON with ETag and 304 support.
	var fetches atomic.Int32
	const etag = `W/"test-etag-1"`
	modelsDevPayload := `{
		"deepseek": {
			"models": {
				"deepseek-custom-v9": {
					"id": "deepseek-custom-v9",
					"name": "DeepSeek Custom V9",
					"canonical_model_id": "deepseek/deepseek-custom-v9",
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "high", "max"]}],
					"modalities": {"input": ["text", "image", "pdf"]},
					"limit": {"context": 512000, "output": 65536}
				}
			}
		},
		"reseller": {
			"models": {
				"deepseek/deepseek-custom-v9": {
					"id": "deepseek/deepseek-custom-v9",
					"name": "Stale Reseller Copy",
					"canonical_model_id": "deepseek/deepseek-custom-v9",
					"reasoning": false,
					"modalities": {"input": ["text"]},
					"limit": {"context": 64000, "output": 4096}
				},
				"ambig-model": {
					"id": "ambig-model",
					"name": "Ambiguous A",
					"canonical_model_id": "vendor-a/ambig-a",
					"reasoning": true,
					"modalities": {"input": ["text"]},
					"limit": {"context": 200000, "output": 16000}
				}
			}
		},
		"other": {
			"models": {
				"ambig-model": {
					"id": "ambig-model",
					"name": "Ambiguous B",
					"canonical_model_id": "vendor-b/ambig-b",
					"reasoning": false,
					"modalities": {"input": ["text", "image"]},
					"limit": {"context": 32000, "output": 4096}
				},
				"embed-1": {
					"id": "embed-1",
					"name": "Embed Only",
					"type": "embedding",
					"limit": {"context": 8192, "output": 0}
				}
			}
		}
	}`
	modelsDevServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("ETag", etag)
		gz := gzip.NewWriter(w)
		_, _ = gz.Write([]byte(modelsDevPayload))
		_ = gz.Close()
	}))
	defer modelsDevServer.Close()

	dataDir := t.TempDir()
	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	catalog.modelsDev = newModelsDevStore(dataDir, modelsDevServer.URL, false)

	// When models.dev sync runs, the cache file is persisted and first-party provider wins over reseller.
	catalog.SyncModelsDev(t.Context())
	if fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1", fetches.Load())
	}
	// A fresh cache within TTL does not re-fetch.
	catalog.SyncModelsDev(t.Context())
	if fetches.Load() != 1 {
		t.Fatalf("second sync within TTL fetched again: %d", fetches.Load())
	}
	// When the cache becomes stale, ETag 304 avoids re-downloading the body.
	idx := catalog.modelsDev.index.Load()
	stale := *idx
	stale.fetchedAt = time.Now().Add(-25 * time.Hour)
	catalog.modelsDev.index.Store(&stale)
	catalog.SyncModelsDev(t.Context())
	if fetches.Load() != 2 {
		t.Fatalf("stale sync fetches = %d, want 2", fetches.Load())
	}

	// Pick a real PiG built-in model to verify built-in auto-matching.
	builtinModels := ai.GetBuiltinModels("anthropic")
	if len(builtinModels) == 0 {
		t.Fatal("expected built-in anthropic models")
	}
	builtinSample := builtinModels[0]

	// Given a custom HTTP provider with static models (no /models call), verify auto-match, fallback defaults, and overrides.
	provider := ProviderSettings{
		ID:      "gw",
		Name:    "Gateway",
		API:     "openai-completions",
		BaseURL: "http://127.0.0.1:9/v1",
		Models: []string{
			builtinSample.ID,
			"deepseek/deepseek-custom-v9",
			"deepseek-custom-v9-20261201",
			"unknown-private-model",
			"qwen3:32b-q4_k_m",
			"auto",
			"ambig-model",
			"overridden-model",
		},
		ModelConfigs: map[string]ModelConfig{
			"overridden-model": {
				ContextWindow:   65536,
				MaxOutputTokens: 8192,
				Reasoning:       false,
				Input:           []ai.ModelInputModality{ai.ModelInputText, ai.ModelInputImage},
			},
		},
	}
	d, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := d.Wait(t.Context()); err != nil || len(failures) != 0 {
		t.Fatalf("configure static provider: %v %v", failures, err)
	}

	// Built-in match preserves custom provider API/BaseURL and copies capabilities.
	gotBuiltin := catalog.Models.GetModel("gw", builtinSample.ID)
	if gotBuiltin == nil {
		t.Fatalf("missing builtin-matched model %s", builtinSample.ID)
	}
	if gotBuiltin.ProviderMeta.API != ai.API("openai-completions") || gotBuiltin.ProviderMeta.BaseURL != "http://127.0.0.1:9/v1" {
		t.Fatalf("transport metadata overwritten: %+v", gotBuiltin.ProviderMeta)
	}
	if gotBuiltin.Capabilities.ContextWindow != builtinSample.Capabilities.ContextWindow ||
		gotBuiltin.Capabilities.MaxOutputTokens != builtinSample.Capabilities.MaxOutputTokens ||
		gotBuiltin.Capabilities.SupportsImages != slices.Contains(gotBuiltin.Input, ai.ModelInputImage) {
		t.Fatalf("builtin caps mismatch: got %+v, want %+v", gotBuiltin.Capabilities, builtinSample.Capabilities)
	}

	// models.dev match (exact and date-stripped) picks first-party 512k/65536/reasoning+max/vision.
	for _, id := range []string{"deepseek/deepseek-custom-v9", "deepseek-custom-v9-20261201"} {
		m := catalog.Models.GetModel("gw", id)
		if m == nil {
			t.Fatalf("missing models.dev model %s", id)
		}
		if m.Capabilities.ContextWindow != 512000 || m.Capabilities.MaxOutputTokens != 65536 || !m.ProviderMeta.Reasoning || !m.Capabilities.SupportsImages || !slices.Contains(m.Input, ai.ModelInputImage) {
			t.Fatalf("%s caps = %+v input=%v", id, m.Capabilities, m.Input)
		}
		if levels := ai.GetSupportedThinkingLevels(m); !slices.Contains(levels, ai.ThinkingMax) {
			t.Fatalf("%s thinking levels = %v, want max", id, levels)
		}
	}

	// Unmatched, Ollama tag, generic name, and conflicting bare ID fall back to 272k/32k/text/reasoning=true/toolUse=true.
	for _, id := range []string{"unknown-private-model", "qwen3:32b-q4_k_m", "auto", "ambig-model"} {
		m := catalog.Models.GetModel("gw", id)
		if m == nil {
			t.Fatalf("missing fallback model %s", id)
		}
		if m.Capabilities.ContextWindow != DefaultCustomContextWindow ||
			m.Capabilities.MaxOutputTokens != DefaultCustomMaxOutputTokens ||
			!m.Capabilities.SupportsToolUse ||
			!m.ProviderMeta.Reasoning ||
			m.Capabilities.SupportsImages ||
			!slices.Equal(m.Input, []ai.ModelInputModality{ai.ModelInputText}) {
			t.Fatalf("%s fallback = caps:%+v reasoning:%v input:%v", id, m.Capabilities, m.ProviderMeta.Reasoning, m.Input)
		}
	}

	// User ModelConfig overrides defaults cleanly.
	overridden := catalog.Models.GetModel("gw", "overridden-model")
	if overridden == nil || overridden.Capabilities.ContextWindow != 65536 || overridden.Capabilities.MaxOutputTokens != 8192 || overridden.ProviderMeta.Reasoning || !overridden.Capabilities.SupportsImages {
		t.Fatalf("overridden model = %+v", overridden)
	}

	// Template search returns both built-in and models.dev entries and excludes embeddings.
	templates := catalog.SearchModelTemplates("deepseek-custom-v9", 10)
	if len(templates) != 1 || templates[0].Source != "models.dev" || templates[0].ContextWindow != 512000 {
		t.Fatalf("template search = %+v", templates)
	}
	if embedTemplates := catalog.SearchModelTemplates("embed-1", 10); len(embedTemplates) != 0 {
		t.Fatalf("embedding model leaked into templates: %+v", embedTemplates)
	}

	// Offline restart reads persisted disk cache even when models.dev endpoint is down.
	modelsDevServer.Close()
	offlineCatalog := newCatalog(false, "")
	defer offlineCatalog.Models.Close()
	offlineCatalog.modelsDev = newModelsDevStore(dataDir, modelsDevServer.URL, false)
	offlineCatalog.SyncModelsDev(t.Context())
	resolved, matched := offlineCatalog.resolveCustomModel(provider, "deepseek/deepseek-custom-v9", nil)
	if !matched || resolved.Capabilities.ContextWindow != 512000 {
		t.Fatalf("offline cache lookup failed: matched=%v caps=%+v", matched, resolved.Capabilities)
	}
	cacheRaw, err := os.ReadFile(filepath.Join(dataDir, "cache", "models-dev.json"))
	if err != nil {
		t.Fatalf("disk cache missing: %v", err)
	}
	var cached modelsDevCacheFile
	if err := json.Unmarshal(cacheRaw, &cached); err != nil || len(cached.Models) == 0 {
		t.Fatalf("invalid disk cache: %v %+v", err, cached)
	}
}

func TestUserUpstreamModelsRespectExplicitFieldsAndOverridePriority(t *testing.T) {
	t.Parallel()
	// Given an upstream /models endpoint where one model omits reasoning and another sets explicit limits.
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"plain-unmatched"},
			{"id":"upstream-explicit","display_name":"Upstream Explicit","context_window":40960,"max_output_tokens":4096,"reasoning":false},
			{"id":"user-wins","context_window":40960,"max_output_tokens":4096,"reasoning":false}
		]}`))
	}))
	defer endpoint.Close()

	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	d, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{
		ID:      "gw",
		Name:    "Gateway",
		API:     "openai-completions",
		BaseURL: endpoint.URL,
		ModelConfigs: map[string]ModelConfig{
			"user-wins": {
				ContextWindow:   200000,
				MaxOutputTokens: 16384,
				Reasoning:       true,
				Input:           []ai.ModelInputModality{ai.ModelInputText, ai.ModelInputImage},
			},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := d.Wait(t.Context()); err != nil || len(failures) != 0 {
		t.Fatalf("configure: %v %v", failures, err)
	}

	// Omitted reasoning in /models keeps default reasoning=true instead of forcing false.
	plain := catalog.Models.GetModel("gw", "plain-unmatched")
	if plain == nil || plain.Capabilities.ContextWindow != DefaultCustomContextWindow || !plain.ProviderMeta.Reasoning {
		t.Fatalf("plain-unmatched = %+v", plain)
	}
	// Explicit upstream fields override fallback defaults.
	up := catalog.Models.GetModel("gw", "upstream-explicit")
	if up == nil || up.DisplayName != "Upstream Explicit" || up.Capabilities.ContextWindow != 40960 || up.Capabilities.MaxOutputTokens != 4096 || up.ProviderMeta.Reasoning {
		t.Fatalf("upstream-explicit = %+v", up)
	}
	// User ModelConfig overrides upstream explicit fields.
	userWins := catalog.Models.GetModel("gw", "user-wins")
	if userWins == nil || userWins.Capabilities.ContextWindow != 200000 || userWins.Capabilities.MaxOutputTokens != 16384 || !userWins.ProviderMeta.Reasoning || !userWins.Capabilities.SupportsImages {
		t.Fatalf("user-wins = %+v", userWins)
	}
}
