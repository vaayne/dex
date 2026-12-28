package app_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserAddsTwoInstancesOfOneOfflineCatalogProvider(t *testing.T) {
	t.Parallel()
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	var catalog struct {
		Directory []engine.CatalogProvider `json:"directory"`
	}
	d.must(t, http.MethodGet, "/api/settings", nil, &catalog)
	if !slices.ContainsFunc(catalog.Directory, func(p engine.CatalogProvider) bool {
		return p.ID == "deepseek" && p.API == "openai-completions" && p.BaseURL == "https://api.deepseek.com"
	}) {
		t.Fatal("DeepSeek is absent from offline settings")
	}
	for _, id := range []string{"deepseek-test-a", "deepseek-test-b"} {
		d.must(t, http.MethodPut, "/api/settings/providers/"+id, map[string]any{
			"directoryId": "deepseek", "name": id, "api": "openai-completions", "baseUrl": "http://127.0.0.1:1/" + id, "apiKey": "fake-" + id,
		}, nil)
	}
	var models struct {
		Models []engine.ModelInfo `json:"models"`
	}
	d.must(t, http.MethodGet, "/api/models", nil, &models)
	for _, id := range []string{"deepseek-test-a", "deepseek-test-b"} {
		if !slices.ContainsFunc(models.Models, func(m engine.ModelInfo) bool { return m.Provider == id }) {
			t.Errorf("%s has no offline model choices", id)
		}
	}
	status, settings := d.call(t, http.MethodGet, "/api/settings", nil)
	if status != http.StatusOK || strings.Contains(settings, "fake-deepseek") {
		t.Fatal("settings exposed a saved key")
	}
	d.must(t, http.MethodPut, "/api/settings/providers/deepseek-test-a", map[string]string{
		"api": "openai-completions", "baseUrl": "http://127.0.0.1:1/new",
	}, nil, http.StatusBadRequest)
	d.must(t, http.MethodPost, "/api/settings/provider-models", map[string]string{
		"providerId": "deepseek-test-a", "api": "openai-completions", "baseUrl": "http://127.0.0.1:1/new",
	}, nil, http.StatusBadRequest)
}

func TestUserSendsProtocolSpecificAuthenticationFromSavedConnection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, directory, api, model, path string
		conn                              map[string]string
		header, auth, token               string
	}{
		{"azure", "azure", "azure-openai", "test", "/openai/deployments/my-deployment/chat/completions?api-version=2024-10-21",
			map[string]string{"deployment": "my-deployment", "apiVersion": "2024-10-21"}, "api-key", "fake-primary", ""},
		{"workers", "cloudflare-workers-ai", "openai-completions", "@cf/test", "/chat/completions",
			nil, "Authorization", "Bearer fake-primary", ""},
		{"gateway", "cloudflare-ai-gateway", "openai-completions", "openai/test", "/chat/completions",
			nil, "cf-aig-authorization", "Bearer fake-primary", ""},
		{"bedrock-bearer", "amazon-bedrock", "bedrock-converse-stream", "eu.anthropic.test", "/model/eu.anthropic.test/converse-stream",
			map[string]string{"region": "eu-central-1"}, "Authorization", "Bearer fake-primary", ""},
		{"bedrock-keys", "amazon-bedrock", "bedrock-converse-stream", "eu.anthropic.test", "/model/eu.anthropic.test/converse-stream",
			map[string]string{"region": "eu-central-1", "accessKeyId": "fake-access-id"}, "X-Amz-Security-Token", "fake-session", "fake-session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			received := make(chan *http.Request, 4)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r.Clone(r.Context())
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer endpoint.Close()
			d := startDexWith(t, app.Config{DataDir: t.TempDir()})
			d.must(t, http.MethodPut, "/api/settings/providers/test-instance", map[string]any{
				"api": tc.api, "directoryId": tc.directory, "baseUrl": endpoint.URL, "apiKey": "fake-primary",
				"sessionToken": tc.token, "connection": tc.conn, "models": []string{tc.model},
			}, nil)
			d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
				"name": "Dex", "provider": "test-instance", "modelId": tc.model, "thinkingLevel": "off",
			}, nil)
			d.newSessionWithMessage(t, "Local fixture")
			select {
			case req := <-received:
				if req.Method != http.MethodPost || req.URL.RequestURI() != tc.path || req.Header.Get(tc.header) != tc.auth {
					t.Fatalf("wrong provider request: %s %s, expected %s header", req.Method, req.URL.RequestURI(), tc.header)
				}
				if tc.token != "" && !strings.Contains(req.Header.Get("Authorization"), "Credential=fake-access-id/") {
					t.Fatal("Bedrock did not use the saved access key ID")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("saved connection did not reach the local receiver")
			}
			status, body := d.call(t, http.MethodGet, "/api/settings", nil)
			if status != http.StatusOK || strings.Contains(body, "fake-primary") || strings.Contains(body, "fake-session") {
				t.Fatal("settings exposed a secret or failed")
			}
			t.Logf("captured POST %s using %s", tc.path, tc.header)
		})
	}
}

// OpenRouter uses Messages for this model even though its directory default is Completions.
func TestUserDirectoryProtocolSurvivesRestartAndToolPatch(t *testing.T) {
	t.Parallel()
	const model = "anthropic/claude-sonnet-4.6"
	const api = "openai-completions"
	for _, mode := range []string{"auto", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			received := make(chan string, 8)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r.URL.Path
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer endpoint.Close()
			cfg := app.Config{DataDir: t.TempDir()}
			d := startDexWith(t, cfg)
			// Given a new directory instance with the default API.
			const id = "router-local"
			body := map[string]any{"api": api, "directoryId": "openrouter", "baseUrl": endpoint.URL + "/v1", "apiKey": "fixture", "models": []string{model}}
			d.must(t, http.MethodPut, "/api/settings/providers/"+id, body, nil)
			main := d.mainSession(t)
			patch := map[string]string{"id": id, "name": "Renamed"}
			if mode == "explicit" {
				patch["api"] = api
			}
			var result struct {
				Mode string `json:"apiMode"`
			}
			taskToolJSON(t, d, main, "provider_update", patch, &result)
			if result.Mode != mode {
				t.Errorf("tool returned mode %q, want %s", result.Mode, mode)
			}
			// When the saved configuration is loaded by a new process.
			d.stop()
			d = startDexWith(t, cfg)
			var settings struct {
				Providers []struct {
					ID   string `json:"id"`
					Mode string `json:"apiMode"`
				} `json:"providers"`
				Protocols map[string]struct {
					Discovery bool `json:"discovery"`
				} `json:"protocols"`
			}
			d.must(t, http.MethodGet, "/api/settings", nil, &settings)
			if !settings.Protocols[api].Discovery {
				t.Error("missing protocol description")
			}
			var saved string
			for _, p := range settings.Providers {
				if p.ID == id {
					saved = p.Mode
				}
			}
			if saved != mode {
				t.Errorf("saved mode = %q, want %s", saved, mode)
			}
			d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": id, "modelId": model, "thinkingLevel": "off"}, nil)
			d.newSessionWithMessage(t, "Local fixture")
			// Then explicit selection of the same API changes the protocol on the wire.
			want := "/v1/messages"
			if mode == "explicit" {
				want = "/v1/chat/completions"
			}
			select {
			case path := <-received:
				if path != want {
					t.Fatalf("request path = %q, want %q", path, want)
				}
				t.Logf("%s sent %s", mode, path)
			case <-time.After(15 * time.Second):
				t.Fatal("no local request")
			}
		})
	}
}

func TestUserEditsHistoricalDirectoryProviderWithoutChangingProtocol(t *testing.T) {
	t.Parallel()
	// Given a historical directory row with no record of how the API was chosen.
	paths := make(chan string, 4)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer endpoint.Close()
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(t.Context(), `INSERT INTO providers
 (id,name,api,base_url,api_key,models,created_at,directory_id)
 VALUES ('old-router','Old','openai-completions',?,'local-only','anthropic/claude-sonnet-4.6',1,'openrouter')`, endpoint.URL+"/v1")
	if closeErr := conn.Close(); err != nil || closeErr != nil {
		t.Fatalf("fixture: %v, %v", err, closeErr)
	}
	// When a tool updates an unrelated setting.
	d := startDex(t, dir, "")
	var result struct {
		Mode string `json:"apiMode"`
	}
	taskToolJSON(t, d, d.mainSession(t), "provider_update", map[string]string{"id": "old-router", "name": "Edited"}, &result)
	if result.Mode != "" {
		t.Fatalf("inferred mode %q from historical API", result.Mode)
	}
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "old-router", "modelId": "anthropic/claude-sonnet-4.6", "thinkingLevel": "off"}, nil)
	d.newSessionWithMessage(t, "Local fixture")
	// Then the previous protocol is still in use.
	select {
	case path := <-paths:
		if path != "/v1/chat/completions" {
			t.Fatalf("unexpected route %q", path)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no local request")
	}
}
