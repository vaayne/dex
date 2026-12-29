package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/server"
)

const (
	immutableCache   = "public, max-age=31536000, immutable"
	publicImageCache = "public, max-age=86400"
)

func TestUserReceivesCachePolicyForEmbeddedUI(t *testing.T) {
	t.Parallel()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := account.InitializeInstallation(t.Context(), conn, ""); err != nil {
		t.Fatal(err)
	}
	h := server.EmbeddedHandler(server.New(server.Config{WebHandler: Handler(), AccountDB: conn}), conn)
	for _, tc := range []struct {
		path, cache string
	}{
		{"/", "no-cache"},
		{"/bots", "no-cache"},
		{"/api/health", "no-store"},
	} {
		assertCacheResponse(t, h, http.MethodGet, tc.path, "", http.StatusOK, tc.cache)
	}
	for _, ext := range []string{"js", "css", "woff2"} {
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
