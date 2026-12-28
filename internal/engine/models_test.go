package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserCatalogDiscoversModelsAndReplacesCredentials(t *testing.T) {
	// Given an ambient key that must not authorize models.
	t.Setenv("OPENAI_API_KEY", "parent-secret")
	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	available, err := catalog.Available(t.Context())
	if err != nil || len(available) != 0 {
		t.Fatalf("ambient credential accepted: %v %v", available, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("discovery request: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"reason","display_name":"Reason","reasoning":true,"context_window":8192}]}`))
	}))
	defer server.Close()
	d, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "local", Name: "Local", API: "openai-completions", BaseURL: server.URL, APIKey: "test-key"}})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := d.Wait(t.Context())
	if err != nil || len(failures) != 0 {
		t.Fatalf("configure: %v %v", failures, err)
	}
	available, err = catalog.Available(t.Context())
	if err != nil || len(available) != 1 || available[0].Name != "Reason" || len(available[0].ThinkingLevels) < 2 {
		t.Fatalf("models: %#v %v", available, err)
	}
	d, err = catalog.ConfigureAsync(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	available, err = catalog.Available(t.Context())
	if err != nil || len(available) != 0 {
		t.Fatalf("stale models: %#v %v", available, err)
	}
}
func TestUserBedrockModelsHaveARegisteredProvider(t *testing.T) {
	t.Parallel()
	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	const id = "us.anthropic.claude-sonnet-4-6"
	if _, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "amazon-bedrock", Models: []string{id}, APIKey: "test"}}); err != nil {
		t.Fatal(err)
	}
	model := catalog.Models.GetModel("amazon-bedrock", id)
	if model == nil {
		t.Fatal("Bedrock model is missing from the catalog")
	}
	if _, err := ai.ProviderStream(ai.APIBedrockConverseStream); err != nil {
		t.Fatalf("Bedrock provider is not registered: %v", err)
	}
}

func TestUserFakeProviderStreamsWithoutCredentials(t *testing.T) {
	t.Parallel()
	catalog := newCatalog(true, "")
	defer catalog.Models.Close()
	for _, id := range []string{"echo", "shout", "think", "context"} {
		model := catalog.Models.GetModel("faux", id)
		result := catalog.Models.CompleteSimple(t.Context(), model, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}})
		if result.ErrorMessage != "" || !strings.Contains(ai.ContentText(result.Content), "hello") {
			t.Fatalf("%s: %#v", id, result)
		}
	}
}
func TestUserDiscoveryFailureDoesNotExposeSecrets(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "SECRET", http.StatusServiceUnavailable) }))
	defer server.Close()
	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	d, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "local", API: "openai-responses", BaseURL: server.URL + "/SECRET", APIKey: "SECRET"}})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := d.Wait(t.Context())
	if err != nil || !strings.Contains(failures["local"], "HTTP 503") || strings.Contains(failures["local"], "SECRET") {
		t.Fatalf("failure: %v %v", failures, err)
	}
}

func TestUserCustomAPIsUseTheirDiscoveryContracts(t *testing.T) {
	t.Parallel()
	for _, api := range []string{"openai-completions", "openai-responses", "anthropic-messages"} {
		t.Run(api, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wantPath := "/v1/models"
				if api == "anthropic-messages" {
					if r.Header.Get("x-api-key") != "test" || r.Header.Get("anthropic-version") == "" {
						t.Error("missing Anthropic headers")
					}
				} else if r.Header.Get("Authorization") != "Bearer test" {
					t.Error("missing OpenAI header")
				}
				if r.URL.Path != wantPath {
					t.Errorf("discovery path %q", r.URL.Path)
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"chat"}]}`))
			}))
			defer server.Close()
			base := server.URL
			if api != "anthropic-messages" {
				base += "/v1"
			}
			catalog := newCatalog(false, "")
			defer catalog.Models.Close()
			d, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "custom", API: api, BaseURL: base, APIKey: "test"}})
			if err != nil {
				t.Fatal(err)
			}
			failures, err := d.Wait(t.Context())
			if err != nil || len(failures) > 0 {
				t.Fatalf("configure: %v %v", failures, err)
			}
			model := catalog.Models.GetModel("custom", "chat")
			if model == nil || string(model.ProviderMeta.API) != api {
				t.Fatalf("discovered model: %#v", model)
			}
		})
	}
}

// Observe the request deadline, then send the request through the real HTTP transport.
type discoveryDeadlineTransport struct {
	http.RoundTripper
	requests chan *http.Request
}

func (t discoveryDeadlineTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.requests <- request
	return t.RoundTripper.RoundTrip(request)
}
func TestUserModelDiscoveryHasABoundedRequestAndCanBeCanceled(t *testing.T) {
	// Given a provider that accepts a request but never sends a response.
	started, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	requests := make(chan *http.Request, 1)
	previousClient := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: discoveryDeadlineTransport{RoundTripper: server.Client().Transport, requests: requests}}
	catalog := newCatalog(false, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); catalog.Models.Close(); server.Close(); http.DefaultClient = previousClient }()
	finished := make(chan error, 1)
	before := time.Now()
	go func() {
		d, err := catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "unresponsive", API: "openai-completions", BaseURL: server.URL + "/private-url", APIKey: "private-key"}})
		if err == nil {
			_, err = d.Wait(ctx)
		}
		finished <- err
	}()
	var request *http.Request
	select {
	case request = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("discovery request did not start")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not receive discovery request")
	}
	// The native request has a 30-second bound even when the caller has no deadline.
	deadline, ok := request.Context().Deadline()
	if !ok || deadline.Before(before.Add(30*time.Second)) || deadline.After(time.Now().Add(30*time.Second)) {
		t.Fatal("model discovery request has no 30-second deadline")
	}
	// When the caller cancels, its wait stops. Catalog shutdown stops the saved discovery.
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled discovery: %v", err)
		}
		if strings.Contains(err.Error(), "private-key") || strings.Contains(err.Error(), server.URL) || strings.Contains(err.Error(), "private-url") {
			t.Fatal("discovery error exposed credentials or URL")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("catalog did not stop after cancellation")
	}
	if err := catalog.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP request did not stop after cancellation")
	}
	if catalog.Models.GetProvider("unresponsive") == nil {
		t.Fatal("failed discovery removed the configured provider")
	}
}

func TestUserKeyOnlyProviderDoesNotSelectModels(t *testing.T) {
	t.Parallel()
	// Given a provider saved before explicit model selection.
	c := newCatalog(false)
	defer c.Close()
	p := ProviderSettings{ID: "openai", APIKey: "test"}
	// When only a credential is present, no model is available.
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Available(t.Context()); err != nil || len(got) != 0 {
		t.Fatalf("key alone enabled %d models, err %v", len(got), err)
	}
	c.Models.SetProvider(fakeProvider())
	bot := botModels{Models: c.Models, catalog: c, fallback: func(context.Context) ModelRef { return ModelRef{Provider: "faux", ModelID: "echo"} }}
	if got := bot.GetModel(p.ID, "old-id"); got != nil {
		t.Fatalf("key-only provider selected %s", got.ID)
	}
	c.Models.DeleteProvider("faux")
	// Then only the exact configured ID becomes available.
	p.Models = []string{"future-custom-id"}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Available(t.Context()); err != nil || len(got) != 1 || got[0].ID != p.Models[0] {
		t.Fatalf("explicit models = %v, err %v", got, err)
	}
	p.APIKey = "rotated"
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	if key, err := c.ProviderAPIKey(t.Context(), p.ID); err != nil || key != p.APIKey {
		t.Fatalf("provider did not use the replacement key: %v", err)
	}
	if _, err := c.ConfigureAsync(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if c.Models.GetModel(p.ID, p.Models[0]) != nil {
		t.Fatal("removed model still resolves")
	}
	if key, err := c.ProviderAPIKey(t.Context(), p.ID); err != nil || key != "" {
		t.Fatalf("removed provider retained a credential: %v", err)
	}
}

func TestUserRestoresBuiltinFromProviderCatalog(t *testing.T) {
	t.Parallel()
	// Given a saved key and a binding that must not move to another provider.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Error("catalog received credentials")
		}
		_, _ = w.Write([]byte(`{"openai":{"api":"https://invalid.example","models":{"bound":{"name":"Bound","reasoning":true,"reasoning_options":[{"type":"effort","values":["low","max"]}],"modalities":{"input":["image"]},"limit":{"context":8192,"output":512}}}},"openrouter":{"models":{"openai/bound":{"limit":{"context":4096}},"other":{"canonical_model_id":"openai/other","limit":{"context":2048}}}}}`))
	}))
	defer server.Close()
	dir := t.TempDir()
	p := ProviderSettings{ID: "openai", API: "openai-responses", BaseURL: "https://api.openai.com/v1", DirectoryID: "openai", LegacyRoute: "openai", APIKey: "test"}
	start := func() *Catalog {
		c := newCatalog(false)
		t.Cleanup(func() { _ = c.Close() })
		c.modelsDev = newModelsDevStore(dir, server.URL, false)
		if _, err := c.ConfigureStartup(t.Context(), []ProviderSettings{p}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := start()
	// When the initial sync completes, restore the exact binding.
	c.SyncModelsDev(t.Context())
	check := func(c *Catalog) {
		t.Helper()
		m := c.Models.GetModel("openai", "bound")
		if m == nil || m.DisplayName != "Bound" || m.ProviderMeta.BaseURL != "https://api.openai.com/v1" || m.Capabilities.ContextWindow != 8192 || m.Capabilities.MaxOutputTokens != 512 || !m.Capabilities.SupportsImages || !m.ProviderMeta.Reasoning {
			t.Fatalf("bound model = %+v", m)
		}
		if levels := ai.GetSupportedThinkingLevels(m); !slices.Equal(levels, []ai.ModelThinkingLevel{ai.ThinkingOff, ai.ThinkingLow, ai.ThinkingMax}) {
			t.Fatalf("thinking levels = %v", levels)
		}
		if got, err := c.Available(t.Context()); err != nil || len(got) != 1 {
			t.Fatalf("models = %+v, %v", got, err)
		}
	}
	check(c)
	// Then offline startup uses the same catalog and explicit IDs take precedence.
	server.Close()
	check(start())
	p.Models = []string{"other"}
	c = start()
	if m := c.Models.GetModel("openai", "other"); m == nil || m.Capabilities.ContextWindow == 2048 || c.Models.GetModel("openai", "bound") != nil {
		t.Fatalf("explicit model = %+v", m)
	}
	// A failed first sync must finish discovery without selecting a replacement.
	dir = t.TempDir()
	p.Models = nil
	c = start()
	if err := c.ModelReady(p.ID); !errors.Is(err, ErrModelsPending) {
		t.Fatalf("initial discovery = %v", err)
	}
	c.SyncModelsDev(t.Context())
	if err := c.ModelReady(p.ID); err != nil || c.Models.GetModel(p.ID, "bound") != nil {
		t.Fatalf("offline discovery = %v", err)
	}
}

func TestUserKeepsBindingAcrossCatalogVersions(t *testing.T) {
	t.Parallel()
	// Given a fresh v1 template, its canonical ID cannot identify a provider.
	var generation atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			t.Error("reused the legacy ETag")
		}
		switch generation.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			_, _ = w.Write([]byte(`{"openai":{"models":{"bound":{"limit":{"context":2048}}}}}`))
		default:
			_, _ = w.Write([]byte(`{"openai":{"models":{"next":{"limit":{"context":4096}}}}}`))
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	store := newModelsDevStore(dir, server.URL, false)
	if err := store.saveDisk(modelsDevCacheFile{Version: 1, ETag: "legacy", FetchedAt: time.Now().UnixMilli(), Models: []modelSpec{{ID: "openai/bound", ContextWindow: 1024}}}); err != nil {
		t.Fatal(err)
	}
	c := newCatalog(true)
	defer c.Close()
	c.modelsDev = newModelsDevStore(dir, server.URL, false)
	p := ProviderSettings{ID: "openai", API: "openai-responses", BaseURL: "https://api.openai.com/v1", DirectoryID: "openai", LegacyRoute: "openai", APIKey: "test"}
	if _, err := c.ConfigureStartup(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	bot := botModels{Models: c.Models, catalog: c, contextWindow: func(context.Context) int { return 0 }, fallback: func(context.Context) ModelRef { return ModelRef{Provider: "faux", ModelID: "echo"} }}
	// When offline, keep templates available until a full refresh succeeds.
	c.SyncModelsDev(t.Context())
	if spec, ok := c.lookupKnownModel("openai/bound"); !ok || spec.ContextWindow != 1024 || bot.GetModel(p.ID, "bound") != nil {
		t.Fatal("legacy template lost or used as a provider binding")
	}
	c.SyncModelsDev(t.Context())
	if m := bot.GetModel(p.ID, "bound"); m == nil || m.ID != "bound" || m.Capabilities.ContextWindow != 2048 {
		t.Fatalf("refreshed model = %+v", m)
	}
	// Then a later catalog can remove the model without selecting a replacement.
	c.modelsDev.snap.Load().fetchedAt = time.Time{}
	c.SyncModelsDev(t.Context())
	if bot.GetModel(p.ID, "bound") != nil || c.Models.GetModel(p.ID, "next") == nil {
		t.Fatal("stale binding or silent fallback after catalog refresh")
	}
}
