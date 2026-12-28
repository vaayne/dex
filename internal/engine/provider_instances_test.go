package engine

import (
	"context"

	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserCatalogUsesNewestCompleteOfflineSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first := newModelsDevStore(dir, "", true)
	base := first.snap.Load()
	if base == nil || len(base.byProvider["deepseek"]) == 0 {
		t.Fatal("offline startup has no DeepSeek chat model")
	}
	current := modelsDevCacheFile{Version: modelsDevCacheVersion, FetchedAt: base.fetchedAt.Add(time.Millisecond).UnixMilli(),
		ETag: "current", Providers: []CatalogProvider{{ID: "offline", Name: "Offline"}}, Models: []modelSpec{{ID: "offline/chat", Provider: "offline", ModelID: "chat", ContextWindow: 2048}}}
	legacy := current
	legacy.Version, legacy.Providers = 2, nil
	if err := first.saveDisk(legacy); err != nil {
		t.Fatal(err)
	}
	if got := newModelsDevStore(dir, "", true).snap.Load(); got.byProvider["deepseek"] == nil {
		t.Fatal("the model-only cache replaced the embedded directory")
	}
	if err := first.saveDisk(current); err != nil {
		t.Fatal(err)
	}
	if got := newModelsDevStore(dir, "", true).snap.Load(); got.byProvider["offline"]["chat"].ContextWindow != 2048 {
		t.Fatal("the newer complete offline cache was ignored")
	}
	if err := os.WriteFile(first.cachePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := newModelsDevStore(dir, "", true).snap.Load(); got.byProvider["deepseek"] == nil {
		t.Fatal("invalid cache replaced the bundled directory")
	}
}

func TestUserCatalogRetainsSnapshotOnRefreshFailure(t *testing.T) {
	t.Parallel()
	var mode atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			w.Header().Set("ETag", "original")
			_, _ = fmt.Fprint(w, `{"example":{"name":"Example","npm":"@ai-sdk/openai-compatible","api":"https://example.test","models":{"chat":{"limit":{"context":4096}}}}}`)
		case 1:
			if r.Header.Get("If-None-Match") != "original" {
				t.Error("missing original ETag")
			}
			w.WriteHeader(http.StatusNotModified)
		case 2:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			_, _ = fmt.Fprint(w, `{"different":{"models":{"chat":{"limit":{"context":8192}}}}}`)
		}
	}))
	defer server.Close()
	store := newModelsDevStore(t.TempDir(), server.URL, false)
	stale := func() *modelsDevSnapshot {
		previous := *store.snap.Load()
		previous.fetchedAt = time.Now().Add(-25 * time.Hour)
		store.snap.Store(&previous)
		return &previous
	}
	if !store.SyncIfStale(t.Context()) {
		t.Fatal("initial sync failed")
	}
	mode.Store(1)
	stale()
	store.SyncIfStale(t.Context())
	if got := store.snap.Load(); len(got.providers) != 1 || got.providers[0].ID != "example" || time.Since(got.fetchedAt) >= time.Hour {
		t.Fatal("304 must renew the full cached snapshot")
	}
	mode.Store(2)
	old := stale()
	if store.SyncIfStale(t.Context()) || store.snap.Load() != old {
		t.Fatal("HTTP failure replaced the snapshot")
	}
	mode.Store(3)
	store.cachePath = filepath.Join(store.cachePath, "blocked")
	if store.SyncIfStale(t.Context()) || store.snap.Load() != old {
		t.Fatal("write failure replaced the snapshot")
	}
}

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
	c.modelsDev = newModelsDevStore(t.TempDir(), directory.URL, false)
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
	snapshot := *c.modelsDev.snap.Load()
	snapshot.fetchedAt = time.Now().Add(-25 * time.Hour)
	c.modelsDev.snap.Store(&snapshot)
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
