package app_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/app"
)

func TestUserConfiguresCustomProviderModelCapabilities(t *testing.T) {
	t.Parallel()
	modelsDev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("Dex forwarded owner credentials to models.dev")
		}
		_, _ = w.Write([]byte(`{"moonshotai":{"models":{"kimi-k9-test":{
			"id":"kimi-k9-test","name":"Kimi K9 Test","canonical_model_id":"moonshotai/kimi-k9-test",
			"reasoning":true,"modalities":{"input":["text","image"]},"limit":{"context":262144,"output":32768}
		}}}}`))
	}))
	t.Cleanup(modelsDev.Close)

	endpoint := fakeModelsEndpoint(t, "/models", "Authorization", "Bearer k1",
		`{"data":[{"id":"kimi-k9-test"},{"id":"corp-private-llm"}]}`)
	dataDir, homeDir := t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dataDir, ModelsDevURL: modelsDev.URL}, homeDir)

	var tpl struct {
		Models []struct {
			ID            string `json:"id"`
			ContextWindow int    `json:"contextWindow"`
		} `json:"models"`
	}
	eventually(t, "models.dev template indexed", func() (bool, any) {
		tpl.Models = nil
		d.must(t, http.MethodGet, "/api/settings/model-templates?q=kimi-k9-test", nil, &tpl)
		return len(tpl.Models) == 1 && tpl.Models[0].ContextWindow == 262144, tpl
	})

	var listed struct {
		Models []struct {
			ID              string   `json:"id"`
			ContextWindow   int      `json:"contextWindow"`
			MaxOutputTokens int      `json:"maxOutputTokens"`
			Reasoning       bool     `json:"reasoning"`
			Input           []string `json:"input"`
			Matched         bool     `json:"matched"`
		} `json:"models"`
	}
	d.must(t, http.MethodPost, "/api/settings/provider-models", map[string]any{
		"api": "openai-completions", "baseUrl": endpoint, "apiKey": "k1",
	}, &listed)
	if len(listed.Models) != 2 || !listed.Models[0].Matched || listed.Models[0].ContextWindow != 262144 ||
		listed.Models[1].Matched || listed.Models[1].ContextWindow != 272000 || listed.Models[1].MaxOutputTokens != 65536 || !listed.Models[1].Reasoning {
		t.Fatalf("listed = %+v", listed.Models)
	}

	status, raw := d.call(t, http.MethodPut, "/api/settings/providers/gw", map[string]any{
		"api": "openai-completions", "name": "Gateway", "baseUrl": endpoint, "apiKey": "k1",
		"modelConfigs": map[string]any{"corp-private-llm": map[string]any{"contextWindow": 8192, "maxOutputTokens": 16384, "reasoning": false, "input": []string{"text"}}},
	})
	if status != http.StatusBadRequest || !strings.Contains(raw, "max output tokens") {
		t.Fatalf("invalid config: %d %s", status, raw)
	}

	d.must(t, http.MethodPut, "/api/settings/providers/gw", map[string]any{
		"api": "openai-completions", "name": "Gateway", "baseUrl": endpoint, "apiKey": "k1",
		"models": []string{"kimi-k9-test", "corp-private-llm"},
		"modelConfigs": map[string]any{
			"corp-private-llm": map[string]any{"contextWindow": 131072, "maxOutputTokens": 16384, "reasoning": false, "input": []string{"text", "image"}},
			"disabled-orphan":  map[string]any{"contextWindow": 4096, "maxOutputTokens": 1024, "reasoning": false, "input": []string{"text"}},
		},
	}, nil)

	d.stop()
	restarted := startDexHome(t, app.Config{DataDir: dataDir, ModelsDevURL: modelsDev.URL}, homeDir)

	var settingsView struct {
		Providers []struct {
			ModelConfigs map[string]struct {
				ContextWindow int `json:"contextWindow"`
			} `json:"modelConfigs"`
		} `json:"providers"`
	}
	restarted.must(t, http.MethodGet, "/api/settings", nil, &settingsView)
	if len(settingsView.Providers) != 1 || len(settingsView.Providers[0].ModelConfigs) != 1 || settingsView.Providers[0].ModelConfigs["corp-private-llm"].ContextWindow != 131072 {
		t.Fatalf("persisted settings: %+v", settingsView.Providers)
	}

	var catalogModels struct {
		Models []struct {
			Provider        string   `json:"provider"`
			ID              string   `json:"id"`
			Reasoning       bool     `json:"reasoning"`
			Input           []string `json:"input"`
			ThinkingLevels  []string `json:"thinkingLevels"`
			ContextWindow   int      `json:"contextWindow"`
			MaxOutputTokens int      `json:"maxOutputTokens"`
		} `json:"models"`
	}
	restarted.must(t, http.MethodGet, "/api/models", nil, &catalogModels)
	var found int
	for _, m := range catalogModels.Models {
		if m.Provider != "gw" {
			continue
		}
		if m.ID == "kimi-k9-test" && m.ContextWindow == 262144 && m.Reasoning && slices.Contains(m.Input, "image") {
			found++
		}
		if m.ID == "corp-private-llm" && m.ContextWindow == 131072 && m.MaxOutputTokens == 16384 && !m.Reasoning && slices.Equal(m.ThinkingLevels, []string{"off"}) && slices.Contains(m.Input, "image") {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("expected 2 resolved models after restart, got %d in %+v", found, catalogModels.Models)
	}
}
