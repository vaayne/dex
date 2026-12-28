package engine

import (
	"context"

	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserOldModelCannotSendNewProviderKeyToOldAddress(t *testing.T) {
	t.Parallel()
	var oldCalls, newCalls atomic.Int32
	oldEndpoint := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		oldCalls.Add(1)
		t.Errorf("stale model reached the old endpoint: %s", r.URL.Path)
	}))
	defer oldEndpoint.Close()
	newEndpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fake-new" {
			t.Error("new endpoint received the wrong key")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer newEndpoint.Close()
	c := newCatalog(false)
	defer c.Close()
	p := ProviderSettings{ID: "connection", API: "openai-completions", Models: []string{"chat"}, BaseURL: oldEndpoint.URL, APIKey: "fake-old"}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	stale := c.Models.GetModel(p.ID, "chat")
	p.BaseURL, p.APIKey = newEndpoint.URL, "fake-new"
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	result := c.Models.CompleteSimple(t.Context(), stale, ai.Context{})
	if oldCalls.Load() != 0 || !strings.Contains(result.ErrorMessage, "connection or model changed") {
		t.Fatalf("stale model was not rejected: %s", result.ErrorMessage)
	}
	c.Models.CompleteSimple(t.Context(), c.Models.GetModel(p.ID, "chat"), ai.Context{})
	if newCalls.Load() != 1 {
		t.Fatal("current model did not reach the new endpoint")
	}
}

func TestUserProviderRequestsDoNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	c := newCatalog(false)
	defer c.Close()
	p := ProviderSettings{ID: "local", API: "openai-completions", BaseURL: origin.URL, APIKey: "fake-test"}
	if _, err := c.ListProviderModels(t.Context(), p); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Errorf("discovery redirect was not refused: %v", err)
	}
	p.Models = []string{"chat"}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	c.Models.CompleteSimple(t.Context(), c.Models.GetModel(p.ID, "chat"), ai.Context{})
	if hits.Load() != 0 {
		t.Fatal("a provider request reached the redirect target")
	}
}

func TestUserCatalogRefreshKeepsSavedProviderAddress(t *testing.T) {
	t.Parallel()
	var savedCalls, catalogAddressCalls atomic.Int32
	saved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		savedCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fake-saved" {
			t.Error("saved endpoint received the wrong key")
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer saved.Close()
	suggested := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		catalogAddressCalls.Add(1)
		t.Error("Dex contacted the replacement directory address")
	}))
	defer suggested.Close()
	var update atomic.Bool
	directory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("directory server received an instance key")
		}
		if update.Load() {
			_, _ = fmt.Fprintf(w, `{"reseller":{"api":%q,"models":{"replacement":{"limit":{"context":4096}}}}}`, suggested.URL)
		} else {
			_, _ = fmt.Fprintf(w, `{"reseller":{"api":%q,"models":{"bound":{"limit":{"context":4096}}}}}`, saved.URL)
		}
	}))
	defer directory.Close()
	c := newCatalog(true)
	defer c.Close()
	dir := t.TempDir()
	c.modelsDev = newModelsDevStore(dir, directory.URL, false)
	c.SyncModelsDev(t.Context())
	p := ProviderSettings{ID: "first", DirectoryID: "reseller", API: "openai-completions", BaseURL: saved.URL, APIKey: "fake-saved"}
	if _, err := c.ConfigureStartup(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	bot := botModels{Models: c.Models, catalog: c, contextWindow: func(context.Context) int { return 0 },
		fallback: func(context.Context) ModelRef { return ModelRef{Provider: "faux", ModelID: "echo"} }}
	model := bot.GetModel(p.ID, "bound")
	if model == nil {
		t.Fatal("original binding is unavailable")
	}
	c.Models.CompleteSimple(t.Context(), model, ai.Context{})
	update.Store(true)
	c.modelsDev = reloadExpiredCatalog(t, dir, directory.URL)
	c.SyncModelsDev(t.Context())
	if bot.GetModel(p.ID, "bound") != nil {
		t.Fatal("removed model silently selected a fallback")
	}
	model = bot.GetModel(p.ID, "replacement")
	if model == nil {
		t.Fatal("updated directory model is unavailable")
	}
	c.Models.CompleteSimple(t.Context(), model, ai.Context{})
	if savedCalls.Load() != 2 || catalogAddressCalls.Load() != 0 {
		t.Fatal("catalog update changed the credential receiver")
	}
}

func TestUserMigratedRouterUsesItsOriginalModelRoutes(t *testing.T) {
	t.Parallel()
	c := newCatalog(false)
	defer c.Close()
	const claude, gpt = "anthropic/claude-test", "openai/gpt-test"
	p := ProviderSettings{ID: "openrouter", DirectoryID: "openrouter", LegacyRoute: "openrouter", API: "anthropic-messages",
		BaseURL: "https://openrouter.ai/api", APIKey: "fake-router", Models: []string{claude, gpt}}
	if _, err := c.ConfigureStartup(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		id, base string
		api      ai.API
	}{
		{claude, "https://openrouter.ai/api", ai.APIAnthropicMessages},
		{gpt, "https://openrouter.ai/api/v1", ai.APIOpenAICompletions},
	} {
		got := c.Models.GetModel(p.ID, want.id)
		if got == nil || got.ProviderMeta.BaseURL != want.base || got.ProviderMeta.API != want.api {
			t.Fatalf("migration changed route for %s: %+v", want.id, got)
		}
	}
}
