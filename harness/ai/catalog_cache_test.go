package ai_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		{3, 1, "deepseek"},
		{3, time.Now().Add(24 * time.Hour).UnixMilli(), "offline"},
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

	opts := ai.CatalogOptions{SourceURL: server.URL, CachePath: filepath.Join(t.TempDir(), "cache.json")}
	if !ai.NewCatalog(opts).SyncIfStale(t.Context()) {
		t.Fatal("initial sync failed")
	}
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
	if calls.Load() != 2 || len(refreshed.Models("example")) != 1 {
		t.Fatal("304 lost models")
	}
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
