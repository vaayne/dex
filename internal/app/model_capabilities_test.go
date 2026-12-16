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
	// Given a custom HTTP endpoint and a fake models.dev catalog.
	modelsDev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("Dex forwarded owner credentials to models.dev")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"moonshotai": {
				"models": {
					"kimi-k9-test": {
						"id": "kimi-k9-test",
						"name": "Kimi K9 Test",
						"canonical_model_id": "moonshotai/kimi-k9-test",
						"reasoning": true,
						"modalities": {"input": ["text", "image"]},
						"limit": {"context": 262144, "output": 32768}
					}
				}
			}
		}`))
	}))
	t.Cleanup(modelsDev.Close)

	endpoint := fakeModelsEndpoint(t, "/models", "Authorization", "Bearer k1",
		`{"data":[{"id":"kimi-k9-test"},{"id":"corp-private-llm"}]}`)

	dataDir, homeDir := t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dataDir, ModelsDevURL: modelsDev.URL}, homeDir)

	// Wait until the startup models.dev sync populates template search.
	type templateList struct {
		Models []struct {
			ID              string   `json:"id"`
			Name            string   `json:"name"`
			Source          string   `json:"source"`
			ContextWindow   int      `json:"contextWindow"`
			MaxOutputTokens int      `json:"maxOutputTokens"`
			Reasoning       bool     `json:"reasoning"`
			Input           []string `json:"input"`
		} `json:"models"`
	}
	eventually(t, "models.dev template indexed", func() (bool, any) {
		var tpl templateList
		d.must(t, http.MethodGet, "/api/settings/model-templates?q=kimi-k9-test", nil, &tpl)
		return len(tpl.Models) == 1 && tpl.Models[0].ContextWindow == 262144, tpl
	})

	// When the user lists provider models, auto-matched and fallback capabilities are returned.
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
	if len(listed.Models) != 2 {
		t.Fatalf("listed = %+v", listed.Models)
	}
	if !listed.Models[0].Matched || listed.Models[0].ContextWindow != 262144 || !slices.Contains(listed.Models[0].Input, "image") {
		t.Fatalf("matched model = %+v", listed.Models[0])
	}
	if listed.Models[1].Matched || listed.Models[1].ContextWindow != 272000 || listed.Models[1].MaxOutputTokens != 32768 || !listed.Models[1].Reasoning {
		t.Fatalf("fallback model = %+v", listed.Models[1])
	}

	// Invalid modelConfigs are rejected with 400.
	status, raw := d.call(t, http.MethodPut, "/api/settings/providers/gw", map[string]any{
		"api": "openai-completions", "name": "Gateway", "baseUrl": endpoint, "apiKey": "k1",
		"modelConfigs": map[string]any{
			"corp-private-llm": map[string]any{
				"contextWindow": 8192, "maxOutputTokens": 16384, "reasoning": false, "input": []string{"text"},
			},
		},
	})
	if status != http.StatusBadRequest || !strings.Contains(raw, "max output tokens") {
		t.Fatalf("invalid config response: %d %s", status, raw)
	}

	// When the user saves a provider with an override for the private model and restarts Dex,
	// both the auto-matched model and the manual override persist.
	d.must(t, http.MethodPut, "/api/settings/providers/gw", map[string]any{
		"api": "openai-completions", "name": "Gateway", "baseUrl": endpoint, "apiKey": "k1",
		"models": []string{"kimi-k9-test", "corp-private-llm"},
		"modelConfigs": map[string]any{
			"corp-private-llm": map[string]any{
				"contextWindow": 131072, "maxOutputTokens": 16384, "reasoning": false, "input": []string{"text", "image"},
			},
			"disabled-orphan": map[string]any{
				"contextWindow": 4096, "maxOutputTokens": 1024, "reasoning": false, "input": []string{"text"},
			},
		},
	}, nil)

	d.stop()
	restarted := startDexHome(t, app.Config{DataDir: dataDir, ModelsDevURL: modelsDev.URL}, homeDir)

	var settingsView struct {
		Providers []struct {
			ID           string `json:"id"`
			ModelConfigs map[string]struct {
				ContextWindow   int      `json:"contextWindow"`
				MaxOutputTokens int      `json:"maxOutputTokens"`
				Reasoning       bool     `json:"reasoning"`
				Input           []string `json:"input"`
			} `json:"modelConfigs"`
		} `json:"providers"`
	}
	restarted.must(t, http.MethodGet, "/api/settings", nil, &settingsView)
	if len(settingsView.Providers) != 1 || len(settingsView.Providers[0].ModelConfigs) != 1 {
		t.Fatalf("persisted settings (orphan should be pruned): %+v", settingsView.Providers)
	}
	savedCfg := settingsView.Providers[0].ModelConfigs["corp-private-llm"]
	if savedCfg.ContextWindow != 131072 || savedCfg.MaxOutputTokens != 16384 || savedCfg.Reasoning || !slices.Contains(savedCfg.Input, "image") {
		t.Fatalf("saved override = %+v", savedCfg)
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
	var kimiFound, privFound bool
	for _, m := range catalogModels.Models {
		if m.Provider != "gw" {
			continue
		}
		switch m.ID {
		case "kimi-k9-test":
			kimiFound = true
			if m.ContextWindow != 262144 || m.MaxOutputTokens != 32768 || !m.Reasoning || !slices.Contains(m.Input, "image") {
				t.Fatalf("restarted kimi model = %+v", m)
			}
		case "corp-private-llm":
			privFound = true
			if m.ContextWindow != 131072 || m.MaxOutputTokens != 16384 || m.Reasoning || !slices.Equal(m.ThinkingLevels, []string{"off"}) || !slices.Contains(m.Input, "image") {
				t.Fatalf("restarted private model = %+v", m)
			}
		}
	}
	if !kimiFound || !privFound {
		t.Fatalf("missing expected models after restart: kimi=%v priv=%v", kimiFound, privFound)
	}
}
