package engine

import (
	"compress/gzip"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserCustomModelCapabilitiesAutoCompleteAndOverride(t *testing.T) {
	t.Parallel()
	var fetches atomic.Int32
	const etag = `W/"test-etag-1"`
	payload := `{
		"deepseek": {"models": {
			"deepseek-custom-v9": {
				"id": "deepseek-custom-v9", "name": "DeepSeek Custom V9",
				"canonical_model_id": "deepseek/deepseek-custom-v9", "reasoning": true,
				"modalities": {"input": ["text", "image", "pdf"]}, "limit": {"context": 512000, "output": 65536}
			}
		}},
		"reseller": {"models": {
			"deepseek/deepseek-custom-v9": {
				"id": "deepseek/deepseek-custom-v9", "canonical_model_id": "deepseek/deepseek-custom-v9",
				"reasoning": false, "modalities": {"input": ["text"]}, "limit": {"context": 64000, "output": 4096}
			},
			"ambig-model": {
				"id": "ambig-model", "canonical_model_id": "vendor-a/ambig-model",
				"reasoning": true, "modalities": {"input": ["text"]}, "limit": {"context": 200000, "output": 16000}
			}
		}},
		"other": {"models": {
			"ambig-model": {
				"id": "ambig-model", "canonical_model_id": "vendor-b/ambig-model",
				"reasoning": false, "modalities": {"input": ["text", "image"]}, "limit": {"context": 32000, "output": 4096}
			},
			"embed-1": {"id": "embed-1", "type": "embedding", "limit": {"context": 8192, "output": 0}}
		}}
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
		_, _ = gz.Write([]byte(payload))
		_ = gz.Close()
	}))
	defer modelsDevServer.Close()

	dataDir := t.TempDir()
	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	catalog.modelsDev = newModelsDevStore(dataDir, modelsDevServer.URL, false)

	// Initial sync fetches once; within TTL skips; stale sync sends ETag and accepts 304.
	catalog.SyncModelsDev(t.Context())
	catalog.SyncModelsDev(t.Context())
	if fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1", fetches.Load())
	}
	catalog.modelsDev = reloadExpiredCatalog(t, dataDir, modelsDevServer.URL)
	catalog.SyncModelsDev(t.Context())
	if fetches.Load() != 2 {
		t.Fatalf("stale sync fetches = %d, want 2", fetches.Load())
	}

	provider := ProviderSettings{
		ID: "gw", Name: "Gateway", API: "openai-completions", BaseURL: "http://127.0.0.1:9/v1",
		Models: []string{
			"deepseek/deepseek-custom-v9", "deepseek-custom-v9-20261201",
			"unknown-private", "qwen3:32b-q4_k_m", "auto", "ambig-model", "overridden",
		},
		ModelConfigs: map[string]ModelConfig{
			"overridden": {ContextWindow: 65536, MaxOutputTokens: 8192, Reasoning: false, Input: []ai.ModelInputModality{ai.ModelInputText, ai.ModelInputImage}},
		},
	}
	d, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{provider})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := d.Wait(t.Context()); err != nil || len(failures) != 0 {
		t.Fatalf("configure: %v %v", failures, err)
	}

	for _, id := range []string{"deepseek/deepseek-custom-v9", "deepseek-custom-v9-20261201"} {
		m := catalog.Models.GetModel("gw", id)
		if m == nil || m.Capabilities.ContextWindow != 512000 || m.Capabilities.MaxOutputTokens != 65536 || !m.ProviderMeta.Reasoning || !m.Capabilities.SupportsImages {
			t.Fatalf("%s = %+v", id, m)
		}
	}

	for _, id := range []string{"unknown-private", "qwen3:32b-q4_k_m", "auto", "ambig-model"} {
		m := catalog.Models.GetModel("gw", id)
		if m == nil || m.Capabilities.ContextWindow != DefaultCustomContextWindow || m.Capabilities.MaxOutputTokens != DefaultCustomMaxOutputTokens ||
			!m.Capabilities.SupportsToolUse || !m.ProviderMeta.Reasoning || m.Capabilities.SupportsImages {
			t.Fatalf("%s fallback = %+v", id, m)
		}
	}

	if m := catalog.Models.GetModel("gw", "overridden"); m == nil || m.Capabilities.ContextWindow != 65536 || m.Capabilities.MaxOutputTokens != 8192 || m.ProviderMeta.Reasoning || !m.Capabilities.SupportsImages {
		t.Fatalf("overridden = %+v", m)
	}

	if tpls := catalog.SearchModelTemplates("deepseek-custom-v9", 10); len(tpls) != 1 || tpls[0].Source != "models.dev" || tpls[0].ContextWindow != 512000 {
		t.Fatalf("templates = %+v", tpls)
	}
	if tpls := catalog.SearchModelTemplates("embed-1", 10); len(tpls) != 0 {
		t.Fatalf("embedding leaked into templates: %+v", tpls)
	}

	// Offline restart reads persisted disk cache when models.dev is unreachable.
	modelsDevServer.Close()
	offline := newCatalog(false, "")
	defer offline.Models.Close()
	offline.modelsDev = newModelsDevStore(dataDir, modelsDevServer.URL, false)
	offline.SyncModelsDev(t.Context())
	if resolved, matched := offline.resolveCustomModel(provider, "deepseek/deepseek-custom-v9", nil); !matched || resolved == nil || resolved.Capabilities.ContextWindow != 512000 {
		t.Fatalf("offline lookup failed: matched=%v model=%+v", matched, resolved)
	}
}

func TestUserUpstreamModelsRespectExplicitFieldsAndOverridePriority(t *testing.T) {
	t.Parallel()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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
		ID: "gw", Name: "Gateway", API: "openai-completions", BaseURL: endpoint.URL,
		ModelConfigs: map[string]ModelConfig{
			"user-wins": {ContextWindow: 200000, MaxOutputTokens: 16384, Reasoning: true, Input: []ai.ModelInputModality{ai.ModelInputText, ai.ModelInputImage}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := d.Wait(t.Context()); err != nil || len(failures) != 0 {
		t.Fatalf("configure: %v %v", failures, err)
	}

	if m := catalog.Models.GetModel("gw", "plain-unmatched"); m == nil || m.Capabilities.ContextWindow != DefaultCustomContextWindow || !m.ProviderMeta.Reasoning {
		t.Fatalf("plain-unmatched = %+v", m)
	}
	if m := catalog.Models.GetModel("gw", "upstream-explicit"); m == nil || m.DisplayName != "Upstream Explicit" || m.Capabilities.ContextWindow != 40960 || m.Capabilities.MaxOutputTokens != 4096 || m.ProviderMeta.Reasoning {
		t.Fatalf("upstream-explicit = %+v", m)
	}
	if m := catalog.Models.GetModel("gw", "user-wins"); m == nil || m.Capabilities.ContextWindow != 200000 || m.Capabilities.MaxOutputTokens != 16384 || !m.ProviderMeta.Reasoning || !m.Capabilities.SupportsImages {
		t.Fatalf("user-wins = %+v", m)
	}
}

func writeCatalogCache(t *testing.T, dir string, raw []byte) {
	t.Helper()
	path := filepath.Join(dir, "cache", "models-dev.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func reloadExpiredCatalog(t *testing.T, dir, url string) *modelsDevStore {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "cache", "models-dev.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cache map[string]any
	if err := json.Unmarshal(raw, &cache); err != nil {
		t.Fatal(err)
	}
	cache["fetchedAt"] = 1
	raw, err = json.Marshal(cache)
	if err != nil {
		t.Fatal(err)
	}
	writeCatalogCache(t, dir, raw)
	return newModelsDevStore(dir, url, false)
}
