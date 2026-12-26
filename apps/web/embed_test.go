package web

import (
	"encoding/json/v2"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/vaayne/dex/internal/server"
)

const (
	immutableCache   = "public, max-age=31536000, immutable"
	publicImageCache = "public, max-age=86400"
)

func TestUserReceivesCachePolicyForEmbeddedUI(t *testing.T) {
	t.Parallel()
	h := server.New(server.Config{WebHandler: Handler()})
	for _, tc := range []struct {
		path, cache string
	}{
		{"/", "no-cache"},
		{"/bots", "no-cache"},
		{"/api/health", ""},
	} {
		assertCacheResponse(t, h, http.MethodGet, tc.path, "", http.StatusOK, tc.cache)
	}
	for _, ext := range []string{"js", "css", "webp"} {
		paths, err := fs.Glob(files, "dist/assets/*."+ext)
		if err != nil || len(paths) == 0 {
			t.Fatalf("embedded .%s assets: %v, %v", ext, paths, err)
		}
		for _, path := range paths {
			assertCacheResponse(t, h, http.MethodGet, path[len("dist"):], "", http.StatusOK, immutableCache)
		}
	}
}

func TestUserReceivesLongCacheOnlyForSuccessfulHashedAssets(t *testing.T) {
	t.Setenv("GODEBUG", "httpservecontentkeepheaders=1")
	const asset = "/assets/app-aZ09_-bC.js"
	const plush = "/assets/nexo-body-aZ09_-bC.webp"
	h := assetHandler(fstest.MapFS{
		asset[1:]:                         {Data: []byte("test asset")},
		plush[1:]:                         {Data: []byte("test plush texture")},
		"assets/dex-avatar.png":           {Data: []byte("test image")},
		"assets/public.js":                {Data: []byte("test asset")},
		"assets/app-abcdefghi.js":         {Data: []byte("test asset")},
		"assets/app-aZ09_-bC.ttf":         {Data: []byte("test asset")},
		"assets/nested/app-aZ09_-bC.js":   {Data: []byte("test asset")},
		"assets/dir-aZ09_-bC.js/file.txt": {Data: []byte("test asset")},
	})
	for _, tc := range []struct {
		method, path, byteRange string
		status                  int
		cache                   string
	}{
		{http.MethodGet, asset, "", http.StatusOK, immutableCache},
		{http.MethodHead, asset, "", http.StatusOK, immutableCache},
		{http.MethodGet, asset, "bytes=0-2", http.StatusPartialContent, immutableCache},
		{http.MethodGet, asset, "bytes=100-", http.StatusRequestedRangeNotSatisfiable, ""},
		{http.MethodPost, asset, "", http.StatusOK, ""},
		{http.MethodGet, plush, "", http.StatusOK, immutableCache},
		{http.MethodHead, plush, "", http.StatusOK, immutableCache},
		{http.MethodGet, "/assets/dex-avatar.png", "", http.StatusOK, publicImageCache},
		{http.MethodGet, "/assets/bots/cat.webp", "", http.StatusNotFound, ""},
		{http.MethodGet, "/assets/missing-aZ09_-bC.js", "", http.StatusNotFound, ""},
		{http.MethodGet, "/assets/dir-aZ09_-bC.js", "", http.StatusMovedPermanently, ""},
		{http.MethodGet, "/assets/public.js", "", http.StatusOK, ""},
		{http.MethodGet, "/assets/app-abcdefghi.js", "", http.StatusOK, ""},
		{http.MethodGet, "/assets/app-aZ09_-bC.ttf", "", http.StatusOK, ""},
		{http.MethodGet, "/assets/nested/app-aZ09_-bC.js", "", http.StatusOK, ""},
	} {
		assertCacheResponse(t, h, tc.method, tc.path, tc.byteRange, tc.status, tc.cache)
	}
}

func TestUserReceivesTranscriptSurfaceAssetsAndCachePolicy(t *testing.T) {
	t.Parallel()
	h := server.New(server.Config{WebHandler: Handler()})
	assertCacheResponse(t, h, http.MethodGet, "/transcript/transcript-embed.html", "", http.StatusOK, "no-cache")
	assertCacheResponse(t, h, http.MethodGet, "/transcript/manifest.json", "", http.StatusOK, "no-cache")
	assertCacheResponse(t, h, http.MethodGet, "/transcript/assets/missing-aZ09_-bC.js", "", http.StatusNotFound, "")
	assertCacheResponse(t, h, http.MethodGet, "/transcript/unknown", "", http.StatusNotFound, "")

	rawManifest, err := TranscriptManifest()
	if err != nil {
		t.Fatalf("TranscriptManifest(): %v", err)
	}
	var manifest map[string]struct {
		File string   `json:"file"`
		CSS  []string `json:"css"`
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("unmarshal transcript manifest: %v", err)
	}
	entry, ok := manifest["transcript-embed.html"]
	if !ok || entry.File == "" {
		t.Fatalf("manifest missing transcript-embed.html entry: %+v", manifest)
	}
	assertCacheResponse(t, h, http.MethodGet, "/transcript/"+entry.File, "", http.StatusOK, immutableCache)
	if len(entry.CSS) == 0 {
		t.Fatalf("manifest transcript-embed.html missing css assets: %+v", entry)
	}
	assertCacheResponse(t, h, http.MethodGet, "/transcript/"+entry.CSS[0], "", http.StatusOK, immutableCache)
	docEntry, ok := manifest["transcript-document.css"]
	if !ok || docEntry.File == "" {
		t.Fatalf("manifest missing transcript-document.css entry: %+v", manifest)
	}
	assertCacheResponse(t, h, http.MethodGet, "/transcript/"+docEntry.File, "", http.StatusOK, immutableCache)

	html, err := transcriptFiles.ReadFile("dist-transcript/transcript-embed.html")
	if err != nil {
		t.Fatalf("read transcript-embed.html: %v", err)
	}
	for _, wantHref := range []string{"/transcript/" + entry.CSS[0], "/transcript/" + docEntry.File} {
		if !strings.Contains(string(html), wantHref) {
			t.Errorf("transcript-embed.html missing stylesheet link %q", wantHref)
		}
	}
}

func TestUserPublicAssetsDoNotUseViteCacheNames(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir("public/assets")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() && hashedAsset.MatchString("/assets/"+entry.Name()) {
			t.Errorf("public asset %q uses a name reserved for Vite output", entry.Name())
		}
	}
}

func assertCacheResponse(t *testing.T, h http.Handler, method, path, byteRange string, status int, cache string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	res := w.Result()
	defer res.Body.Close()
	if got := res.Header.Get("Cache-Control"); res.StatusCode != status || got != cache {
		t.Errorf("%s %s (Range %q) = %d, Cache-Control %q; want %d, %q", method, path, byteRange, res.StatusCode, got, status, cache)
	}
}
