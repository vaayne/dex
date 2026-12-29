package app_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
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

type providerCapture struct {
	local    http.RoundTripper
	requests chan *http.Request
}

func (c providerCapture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() == "127.0.0.1" {
		return c.local.RoundTrip(r)
	}
	c.requests <- r
	return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody, Request: r}, nil
}

func TestUserChangesProviderTargetByTool(t *testing.T) {
	// Keep the real provider URLs but intercept all non-local requests.
	capture := providerCapture{http.DefaultTransport, make(chan *http.Request, 16)}
	http.DefaultTransport = capture
	t.Cleanup(func() { http.DefaultTransport = capture.local })
	for _, tc := range []struct {
		directory, api, field, old, next, base, override, want, header string
	}{
		{"azure", "azure-openai", "resource", "old", "new", "", "", "https://new.openai.azure.com/openai/deployments/test/chat/completions?api-version=2024-10-21", "api-key"},
		{"amazon-bedrock", "bedrock-converse-stream", "region", "us-east-1", "us-west-2", "", "", "https://bedrock-runtime.us-west-2.amazonaws.com/model/test/converse-stream", "Authorization"},
		{"cloudflare-workers-ai", "openai-completions", "accountId", "old", "new", "", "", "https://api.cloudflare.com/client/v4/accounts/new/ai/v1/chat/completions", "Authorization"},
		{"cloudflare-ai-gateway", "openai-completions", "gatewayId", "old", "new", "", "", "https://gateway.ai.cloudflare.com/v1/acct/new/compat/chat/completions", "cf-aig-authorization"},
		{"azure", "azure-openai", "resource", "old", "new", "https://custom.invalid", "", "https://custom.invalid/openai/deployments/test/chat/completions?api-version=2024-10-21", "api-key"},
		{"amazon-bedrock", "bedrock-converse-stream", "region", "us-east-1", "us-west-2", "", "https://override.invalid", "https://override.invalid/model/test/converse-stream", "Authorization"},
	} {
		name := tc.directory
		if tc.base != "" {
			name += "-custom"
		}
		if tc.override != "" {
			name += "-override"
		}
		t.Run(name, func(t *testing.T) {
			// Given a saved connection with a synthetic key.
			d := startDexWith(t, app.Config{DataDir: t.TempDir()})
			conn := map[string]string{tc.field: tc.old}
			switch tc.directory {
			case "azure":
				conn["deployment"] = "test"
				conn["apiVersion"] = "2024-10-21"
			case "cloudflare-ai-gateway":
				conn["accountId"] = "acct"
			}
			d.must(t, http.MethodPut, "/api/settings/providers/fixture", map[string]any{"api": tc.api, "directoryId": tc.directory, "baseUrl": tc.base, "connection": conn, "apiKey": "old-key", "models": []string{"test"}}, nil)
			main := d.mainSession(t)
			patch := map[string]any{"id": "fixture", "connection": map[string]string{tc.field: tc.next}}
			if tc.override != "" {
				patch["baseUrl"] = tc.override
			}
			if got := taskTool(t, d, main, "provider_update", patch); !strings.Contains(got, "enter a new API key") {
				t.Fatalf("expected credential rejection: %s", got)
			}
			// When Main supplies a replacement key, send a real turn.
			patch["apiKey"] = "new-key"
			var result struct {
				BaseURL string `json:"baseUrl"`
			}
			taskToolJSON(t, d, main, "provider_update", patch, &result)
			d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "fixture", "modelId": "test", "thinkingLevel": "off"}, nil)
			d.newSessionWithMessage(t, "fixture")
			// Then only the updated destination can receive the new key.
			select {
			case r := <-capture.requests:
				if r.URL.String() != tc.want || strings.TrimPrefix(r.Header.Get(tc.header), "Bearer ") != "new-key" {
					t.Fatalf("wrong target or key at %s, want %s", r.URL, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("missing request")
			}
		})
	}
}

func TestUserGoogleToolRoundTripAfterRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ id, directory, api, mode string }{
		{"studio", "google", "google-generative-ai", "auto"},
		{"gateway", "opencode-go", "openai-completions", "auto"},
		{"zen", "opencode", "google-generative-ai", "explicit"},
		{"manual", "", "google-generative-ai", ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			// Given a saved Google connection with a local service.
			var calls atomic.Int32
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil || r.URL.RequestURI() != "/custom/models/gemini-4-argon:streamGenerateContent?alt=sse" || r.Header.Get("x-goog-api-key") != tc.id || r.Header.Values("x-opencode-session") != nil {
					t.Errorf("wrong target, credential or session header %s: %v", r.URL, err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if calls.Add(1) == 1 {
					if !strings.Contains(string(raw), `"functionDeclarations"`) || !strings.Contains(string(raw), `"systemInstruction"`) {
						t.Error("missing system or tools")
					}
					_, _ = fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"functionCall":{"id":"local","name":"bash","args":{"command":"printf synthetic-result"}},"thoughtSignature":"YWJj"}]},"finishReason":"STOP"}]}

`)
					return
				}
				for _, part := range []string{`"functionResponse"`, `"output":"synthetic-result`, `"thoughtSignature":"YWJj"`, `"id":"local"`} {
					if !strings.Contains(string(raw), part) {
						t.Errorf("missing replay of %s", part)
					}
				}
				_, _ = fmt.Fprint(w, `data: {"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}]}

`)
			}))
			defer endpoint.Close()
			cfg := app.Config{DataDir: t.TempDir()}
			d := startDexWith(t, cfg)
			d.must(t, http.MethodPut, "/api/settings/providers/"+tc.id, map[string]any{"api": tc.api, "apiMode": tc.mode, "directoryId": tc.directory, "baseUrl": endpoint.URL + "/custom", "apiKey": tc.id, "models": []string{"gemini-4-argon"}}, nil)
			d.stop()
			// When a new process loads the provider and sends a user message.
			d = startDexWith(t, cfg)
			d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": tc.id, "modelId": "gemini-4-argon", "thinkingLevel": "high"}, nil)
			d.watch(t, d.newSessionWithMessage(t, "Local tool")).until(t, "Google tool answer", answered("done"))
			// Then the second request carries the result of the streamed tool call.
			if calls.Load() != 2 {
				t.Errorf("got %d requests", calls.Load())
			}
		})
	}
}

func TestUserEditsDirectoryModelReasoning(t *testing.T) {
	t.Parallel()
	const model = "moonshotai/kimi-k2.5"
	const protocol = "openai-completions"
	for _, tc := range []struct {
		name, mode     string
		override, want int
		reset          bool
	}{
		{"toggle", "auto", 0, 4096, false},
		{"explicit", "explicit", 0, 4096, false},
		{"custom", "auto", 8192, 8192, false},
		{"reset", "explicit", 8192, 4096, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given the directory rows used by the provider editor.
			cfg := app.Config{DataDir: t.TempDir()}
			d := startDexWith(t, cfg)
			list := func(api string) engine.ModelConfig {
				t.Helper()
				var result struct {
					Models []struct {
						ID string `json:"id"`
						engine.ModelConfig
					} `json:"models"`
				}
				d.must(t, http.MethodPost, "/api/settings/provider-models", map[string]string{"directoryId": "openrouter", "api": api}, &result)
				for _, m := range result.Models {
					if m.ID == model {
						return m.ModelConfig
					}
				}
				t.Fatal("missing directory model")
				return engine.ModelConfig{}
			}
			edit := list(protocol)
			t.Logf("listed %s limit=%d reasoning=%v", protocol, edit.MaxOutputTokens, edit.Reasoning)
			if other := list("openai-responses"); other.MaxOutputTokens != 262144 {
				t.Errorf("Responses limit = %d", other.MaxOutputTokens)
			}
			received := make(chan int, 4)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model string `json:"model"`
					Limit int    `json:"max_completion_tokens"`
				}
				if err := json.UnmarshalRead(r.Body, &body); err != nil || r.URL.Path != "/v1/chat/completions" || body.Model != model {
					t.Errorf("unexpected request %s %s: %v", r.URL.Path, body.Model, err)
				}
				received <- body.Limit
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			}))
			defer endpoint.Close()
			// When changing reasoning saves the entire editor value, then Dex reopens it.
			edit.Reasoning = !edit.Reasoning
			if tc.override != 0 {
				edit.MaxOutputTokens = tc.override
			}
			const url = "/api/settings/providers/router-local"
			body := map[string]any{
				"api": protocol, "apiMode": tc.mode, "directoryId": "openrouter",
				"baseUrl": endpoint.URL + "/v1", "apiKey": "fixture", "models": []string{model},
				"modelConfigs": map[string]engine.ModelConfig{model: edit},
			}
			d.must(t, http.MethodPut, url, body, nil)
			if tc.reset {
				delete(body, "modelConfigs")
				d.must(t, http.MethodPut, url, body, nil)
			}
			d.stop()
			d = startDexWith(t, cfg)
			var settings struct {
				Providers []struct {
					Mode    string                        `json:"apiMode"`
					Configs map[string]engine.ModelConfig `json:"modelConfigs"`
				} `json:"providers"`
			}
			d.must(t, http.MethodGet, "/api/settings", nil, &settings)
			if len(settings.Providers) != 1 || settings.Providers[0].Mode != tc.mode {
				t.Fatal("provider mode did not survive reload")
			}
			saved, ok := settings.Providers[0].Configs[model]
			if ok == tc.reset || ok && (saved.Reasoning != edit.Reasoning || saved.MaxOutputTokens != edit.MaxOutputTokens) {
				t.Fatal("model edit did not survive reload")
			}
			d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "router-local", "modelId": model, "thinkingLevel": "off"}, nil)
			d.newSessionWithMessage(t, "Local fixture")
			// Then the request keeps the effective default unless the user changed it.
			select {
			case limit := <-received:
				t.Logf("%s configured=%v saved=%d reasoning=%v sent=%d", tc.mode, ok, saved.MaxOutputTokens, saved.Reasoning, limit)
				if limit != tc.want {
					t.Errorf("max_completion_tokens = %d, want %d", limit, tc.want)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("no local request")
			}
		})
	}
}
