package app_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/app"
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
