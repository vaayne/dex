package ai_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserCatalogUsesNewestCompleteOfflineSnapshot(t *testing.T) {
	t.Parallel()
	opts := ai.CatalogOptions{CachePath: filepath.Join(t.TempDir(), "cache.json"), Offline: true}
	check := func(provider string) {
		t.Helper()
		if len(ai.NewCatalog(opts).Models(provider)) == 0 {
			t.Fatalf("missing offline models for %s", provider)
		}
	}
	check("deepseek")
	for _, tc := range []struct {
		version   int
		timestamp int64
		want      string
	}{
		{2, time.Now().Add(24 * time.Hour).UnixMilli(), "deepseek"},
		{3, time.Now().Add(24 * time.Hour).UnixMilli(), "deepseek"},
		{4, time.Now().Add(24 * time.Hour).UnixMilli(), "deepseek"},
		{5, 1, "deepseek"},
		{5, time.Now().Add(24 * time.Hour).UnixMilli(), "offline"},
	} {
		raw := fmt.Sprintf(`{"version":%d,"fetchedAt":%d,"providers":[{"id":"offline"}],"models":[{"id":"offline/chat","provider":"offline","modelId":"chat","contextWindow":2048}]}`, tc.version, tc.timestamp)
		if err := os.WriteFile(opts.CachePath, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(tc.want)
	}
	if err := os.WriteFile(opts.CachePath, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check("deepseek")
}

func TestUserCatalogRetainsSnapshotOnRefreshFailure(t *testing.T) {
	t.Parallel()
	var mode, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch mode.Load() {
		case 0:
			if r.Header.Get("If-None-Match") != "" {
				t.Error("sent obsolete image ETag")
			}
			w.Header().Set("ETag", "original")
			_, _ = fmt.Fprint(w, `{"example":{"name":"Example","npm":"@ai-sdk/openai-compatible","api":"https://example.test","models":{
                "chat":{"limit":{"context":4096},"modalities":{"input":["text","image"],"output":["text"]}},
                "art":{"id":"chat","type":"image","modalities":{"input":["text","image"],"output":["image"]}},
                "listen":{"type":"transcription","modalities":{"input":["audio"],"output":["text"]}}
            }}}`)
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

	opts := ai.CatalogOptions{SourceURL: server.URL, CachePath: filepath.Join(t.TempDir(), "cache.json")}
	legacy := fmt.Sprintf(`{"version":4,"etag":"obsolete","fetchedAt":%d,"providers":[{"id":"example"}],"models":[{"provider":"example","modelId":"chat","id":"example/chat","contextWindow":4096}]}`, time.Now().UnixMilli())
	if err := os.WriteFile(opts.CachePath, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	initial := ai.NewCatalog(opts)
	if !initial.SyncIfStale(t.Context()) {
		t.Fatal("initial sync failed")
	}
	checkModels := func(c *ai.Catalog) {
		t.Helper()
		if len(c.Models("example")) != 1 || c.ImageModels("example")["chat"].Operation != ai.ImageGenerationAndEdit ||
			c.AudioModels("example")["listen"].Operation != ai.Transcription {
			t.Fatal("missing chat, image or audio declaration")
		}
		// The directory added editing after the caller enabled generation.
		p := ai.ProviderConfig{ID: "instance", DirectoryID: "example", API: ai.APIOpenAIResponses, BaseURL: server.URL, APIKey: "local",
			ModelConfigs: map[string]ai.ModelConfig{"chat": {Operation: ai.ImageGeneration}}}
		models := c.Provider(p).GetModels()
		if len(models) != 1 || models[0].ID != "chat" || !models[0].Capabilities.SupportsImages {
			t.Error("a directory upgrade hid vision chat")
		}
		before := calls.Load()
		if _, err := p.EditImage(t.Context(), "chat", "edit", samplePNG()); err == nil || calls.Load() != before {
			t.Fatal("a directory upgrade enabled editing")
		}
	}
	checkModels(initial)
	stale := func() *ai.Catalog {
		t.Helper()
		raw, err := os.ReadFile(opts.CachePath)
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
		if err := os.WriteFile(opts.CachePath, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return ai.NewCatalog(opts)
	}
	mode.Store(1)
	stale().SyncIfStale(t.Context())
	refreshed := ai.NewCatalog(opts)
	if calls.Load() != 2 {
		t.Fatal("missing conditional refresh")
	}
	checkModels(refreshed)
	mode.Store(2)
	old := stale()
	if old.SyncIfStale(t.Context()) || calls.Load() != 3 || len(old.Models("example")) != 1 {
		t.Fatal("HTTP failure replaced snapshot")
	}
	mode.Store(3)
	if refreshed.SyncIfStale(t.Context()) || len(refreshed.Models("example")) != 1 {
		t.Fatal("304 did not renew cache")
	}
	if err := os.Remove(opts.CachePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(opts.CachePath, 0700); err != nil {
		t.Fatal(err)
	}
	if old.SyncIfStale(t.Context()) || calls.Load() != 4 || len(old.Models("example")) != 1 {
		t.Fatal("write failure replaced snapshot")
	}
}

func TestCatalogDiscardsLossyAudioCache(t *testing.T) {
	const old = `{"version":3,"etag":"old","fetchedAt":1,"providers":[{"id":"demo"}],"models":[{"provider":"demo","modelId":"recording","id":"demo/recording","contextWindow":2048,"input":["text"]}]}`
	path := filepath.Join(t.TempDir(), "cache.json")
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			t.Error("sent obsolete ETag")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `{"demo":{"models":{
 "recording":{"modalities":{"input":["audio"],"output":["text"]},"limit":{"context":2048}},
 "vision":{"modalities":{"input":["text","image"],"output":["text"]},"limit":{"context":4096}}
 }}}`)
	}))
	defer server.Close()
	opts := ai.CatalogOptions{CachePath: path, SourceURL: server.URL, Offline: true}
	check := func(c *ai.Catalog) {
		t.Helper()
		if _, ok := c.Models("demo")["recording"]; ok {
			t.Error("legacy audio model became a chat candidate")
		}
		if _, ok := c.LookupKnownModel("demo/recording"); ok {
			t.Error("legacy audio model became a chat template")
		}
	}
	check(ai.NewCatalog(opts))
	bundled := ai.NewCatalog(ai.CatalogOptions{CachePath: path, Offline: true})
	check(bundled)
	if len(bundled.Models("deepseek")) == 0 || !slices.Contains(bundled.Models("google")["gemini-robotics-er-2-preview"].Input, "image") {
		t.Fatal("missing bundled chat or vision models")
	}
	opts.Offline = false
	c := ai.NewCatalog(opts)
	if c.SyncIfStale(t.Context()) {
		t.Fatal("accepted unsolicited 304")
	}
	check(c)
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("304 suppressed unconditional refresh")
	}
	opts.Offline = true
	reopened := ai.NewCatalog(opts)
	check(reopened)
	if !slices.Equal(reopened.Models("demo")["vision"].Input, []string{"text", "image"}) {
		t.Fatal("missing cached vision model")
	}
}

func TestUserMediaDeclarations(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cache.json")
	legacy := fmt.Sprintf(`{"version":5,"etag":"old","fetchedAt":%d,"providers":[{"id":"demo"}],"models":[{"provider":"demo","modelId":"chat","id":"demo/chat","contextWindow":4096}]}`, time.Now().Add(time.Hour).UnixMilli())
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			t.Error("sent v5 validator")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `{"demo":{"models":{
 "chat":{"limit":{"context":4096}},
 "jpeg":{"type":"image","modalities":{"input":["text"],"output":["image/jpeg"]}},
 "gen":{"type":"image","modalities":{"input":["text"],"output":["image/png"]}},
 "listen":{"type":"transcription","modalities":{"input":["text"],"output":["text"]}},
 "voice":{"type":"speech","modalities":{"input":["audio"],"output":["audio"]}},
 "shared":{"limit":{"context":4096}},
 "art":{"id":"shared","type":"image","modalities":{"input":["text","image"],"output":["image"]}}
 }}}`)
	}))
	defer server.Close()
	opts := ai.CatalogOptions{SourceURL: server.URL, CachePath: path}
	if ai.NewCatalog(ai.CatalogOptions{Offline: true}).MediaModelDeclarations("openai") == nil {
		t.Fatal("missing bundled baseline")
	}
	c := ai.NewCatalog(opts)
	for _, old := range []*ai.Catalog{c, ai.NewCatalog(ai.CatalogOptions{Offline: true, CachePath: path})} {
		if old.MediaModelDeclarations("demo") != nil {
			t.Fatal("v5 cannot establish absence")
		}
	}
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("v5 did not force a full refresh")
	}
	for _, catalog := range []*ai.Catalog{c, ai.NewCatalog(opts)} {
		want := map[string]ai.Operation{"chat": "", "jpeg": "", "gen": ai.ImageGeneration, "listen": "", "voice": "", "shared": ai.ImageGenerationAndEdit}
		if got := catalog.MediaModelDeclarations("demo"); !maps.Equal(got, want) {
			t.Errorf("declarations: %v", got)
		}
		if len(catalog.AudioModels("demo")) != 0 || len(catalog.ImageModels("demo")) != 2 || len(catalog.Models("demo")) != 2 {
			t.Error("unexpected catalog visibility")
		}
		for _, id := range []string{"jpeg", "listen", "voice"} {
			if m, _ := catalog.ResolveModel(id, ai.ModelOptions{DirectoryID: "demo"}); m != nil {
				t.Errorf("%s became chat", id)
			}
		}
	}
}
