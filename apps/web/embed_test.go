package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/recally-io/dex/internal/server"
)

const immutableCache = "public, max-age=31536000, immutable"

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
	for _, ext := range []string{"js", "css"} {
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
	h := assetHandler(fstest.MapFS{
		asset[1:]:                         {Data: []byte("test asset")},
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

func TestUserReceivesFramePolicyForEmbeddedIndex(t *testing.T) {
	t.Parallel()
	h := Handler()
	for _, tc := range []struct{ agent, frame string }{
		{"Chromium", "'none'"},
		{"DexPlatform/android DexArtifactViewer/1", "'none'"},
		{"DexPlatform/ios DexHtmlPreview/1", "'none'"},
		{"DexPlatform/macos DexHtmlPreview/2 DexArtifactViewer/1", "dex-artifact:"},
		{"DexPlatform/macos DexHtmlPreview/20", "'none'"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/artifacts", nil)
		req.Header.Set("User-Agent", tc.agent)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		want := "frame-src " + tc.frame + "; object-src 'none'; frame-ancestors 'none'"
		if res.Code != http.StatusOK || res.Header().Get("Content-Security-Policy") != want || !slices.Contains(res.Header().Values("Vary"), "User-Agent") || res.Header().Get("X-Dex-Spa-Index") != "1" {
			t.Errorf("%s: index status %d, headers %v; want CSP %q, Vary: User-Agent and index marker", tc.agent, res.Code, res.Header(), want)
		}
	}
}
