package ai_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserDiscoversModelsWithoutHost(t *testing.T) {
	t.Parallel()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "local" || r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Errorf("unexpected discovery %s", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"my-model","context_window":1234,"reasoning":false}]}`)
	}))
	defer endpoint.Close()
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	p := ai.ProviderConfig{ID: "first", API: ai.APIAnthropicMessages, BaseURL: endpoint.URL, APIKey: "local"}
	models, matched, err := c.Discover(t.Context(), p)
	if err != nil || len(models) != 1 || !matched[0] || models[0].ProviderID() != "first" || models[0].Capabilities.ContextWindow != 1234 || models[0].ProviderMeta.Reasoning {
		t.Fatalf("models = %v, %v", models, err)
	}
}

func TestUserDirectoryProtocolSelection(t *testing.T) {
	t.Parallel()
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	const id = "anthropic/claude-sonnet-4.6"
	for _, tc := range []struct {
		mode, model string
		want        ai.API
	}{
		{"auto", id, ai.APIAnthropicMessages}, {"auto", id + ":batch", ai.APIOpenAICompletions},
		{"explicit", id, ai.APIOpenAICompletions}, {"", id, ai.APIOpenAICompletions},
	} {
		p := ai.ProviderConfig{ID: "my-account", DirectoryID: "openrouter", API: ai.APIOpenAICompletions, APIMode: tc.mode, BaseURL: "https://custom.invalid/v1", Models: []string{tc.model}}
		m := c.Provider(p).GetModels()[0]
		if m.ProviderMeta.API != tc.want || m.ProviderMeta.BaseURL != p.BaseURL || m.ProviderID() != p.ID {
			t.Fatalf("%q %s: %+v", tc.mode, tc.model, m.ProviderMeta)
		}
	}
}

func TestUserBuildsConnectionFromProviderParameters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		config ai.ProviderConfig
		want   string
	}{
		{ai.ProviderConfig{API: ai.APIAzureOpenAI, Connection: ai.ProviderConnection{Resource: "r", Deployment: "d", APIVersion: "v"}}, "https://r.openai.azure.com"},
		{ai.ProviderConfig{API: ai.APIBedrockConverseStream, Connection: ai.ProviderConnection{Region: "eu-central-1"}}, "https://bedrock-runtime.eu-central-1.amazonaws.com"},
		{ai.ProviderConfig{DirectoryID: "cloudflare-ai-gateway", Connection: ai.ProviderConnection{AccountID: "a", GatewayID: "g"}}, "https://gateway.ai.cloudflare.com/v1/a/g/compat"},
		{ai.ProviderConfig{DirectoryID: "cloudflare-workers-ai", Connection: ai.ProviderConnection{AccountID: "a"}}, "https://api.cloudflare.com/client/v4/accounts/a/ai/v1"},
		{ai.ProviderConfig{API: ai.APIBedrockConverseStream, BaseURL: "https://custom.invalid"}, ""},
		{ai.ProviderConfig{API: ai.APIAzureOpenAI, BaseURL: "https://custom.invalid"}, ""},
		{ai.ProviderConfig{DirectoryID: "cloudflare-ai-gateway", Connection: ai.ProviderConnection{AccountID: "a"}}, ""},
	} {
		got, err := tc.config.Endpoint()
		if (err == nil) != (tc.want != "") || got != tc.want {
			t.Errorf("%s %s: got %q, %v", tc.config.API, tc.config.DirectoryID, got, err)
		}
	}
	cfg := ai.ProviderConfig{BaseURL: "https://example.invalid", API: ai.APIOpenAICompletions}
	if !cfg.SupportsSpeech() {
		t.Fatal("generic speech endpoint rejected")
	}
	cfg.DirectoryID = "cloudflare-ai-gateway"
	if cfg.SupportsSpeech() {
		t.Fatal("gateway cannot be used for speech")
	}
	cfg.DirectoryID = ""
	cfg.LegacyRoute = "openai"
	if cfg.SupportsSpeech() {
		t.Fatal("legacy endpoint cannot be used for speech")
	}
	cfg = ai.ProviderConfig{API: ai.APIBedrockConverseStream, APIKey: "local", SessionToken: "temp"}
	if cfg.ValidateCredentials() == nil {
		t.Fatal("session token accepted without an access key ID")
	}
}

func TestUserGatewayRoutesBoundModelsWithoutChangingTheirIDs(t *testing.T) {
	t.Parallel()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprint(w, `{"cloudflare-ai-gateway":{"npm":"ai-gateway-provider","models":{"anthropic/claude-opus-4.6":{"limit":{"context":4096}},"openai/gpt-5.4":{"limit":{"context":4096}}}}}`)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil {
			t.Error(err)
		}
		want := map[string]string{"/custom/messages": "claude-opus-4-6", "/custom/responses": "gpt-5.4"}
		if body.Model == "" || want[r.URL.Path] != body.Model || r.Header.Get("cf-aig-authorization") != "Bearer fixture" || r.Header.Get("x-api-key") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("wrong gateway request %s %s", r.URL.Path, body.Model)
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer endpoint.Close()
	c := ai.NewCatalog(ai.CatalogOptions{SourceURL: endpoint.URL})
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("missing directory")
	}
	p := ai.ProviderConfig{ID: "gateway-local", DirectoryID: "cloudflare-ai-gateway", API: ai.APIOpenAICompletions, APIMode: ai.APIAuto, BaseURL: endpoint.URL + "/custom", APIKey: "fixture"}
	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(c.Provider(p))
	for _, id := range []string{"anthropic/claude-opus-4.6", "openai/gpt-5.4"} {
		m := models.GetModel(p.ID, id)
		if m == nil {
			t.Fatalf("missing binding %s", id)
		}
		result := models.CompleteSimple(t.Context(), m, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("local")}}})
		if m.ID != id || !strings.Contains(result.ErrorMessage, "400") {
			t.Fatalf("model %q result %v", m.ID, result.ErrorMessage)
		}
	}
}
