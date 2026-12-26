package webshell

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/andybalholm/brotli"
)

func compressBrotli(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := brotli.NewWriterLevel(&buf, brotli.BestCompression)
	if _, err := w.Write(raw); err != nil {
		t.Fatalf("write brotli: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close brotli: %v", err)
	}
	return buf.Bytes()
}

func testDistFS(t *testing.T) (fstest.MapFS, []byte, []byte) {
	t.Helper()
	wasmRaw := []byte("\x00asm\x01\x00\x00\x00dex-wasm-payload")
	wasmBr := compressBrotli(t, wasmRaw)
	jsRaw := []byte("export const boot = true;\n")
	jsBr := compressBrotli(t, jsRaw)
	indexHTML := []byte("<!doctype html><html><head></head><body>dex-nsgo</body></html>")
	nsgoJSON := []byte(`{"wasm":"app.0123456789.wasm"}`)

	fsys := fstest.MapFS{
		".gitkeep":                       {Data: nil},
		"index.html":                     {Data: indexHTML},
		"nsgo.json.br":                   {Data: compressBrotli(t, nsgoJSON)},
		"app.0123456789.wasm.br":         {Data: wasmBr},
		"nsgo.abcdef0123.js.br":          {Data: jsBr},
		"icon.0123456789.png":            {Data: []byte("png-bytes")},
		"manifest.webmanifest.br":        {Data: compressBrotli(t, []byte(`{"name":"Dex"}`))},
		"chunk-board.deadbeef01.wasm.br": {Data: wasmBr},
	}
	return fsys, wasmRaw, wasmBr
}

func TestWebShellNegotiatesCompressionAndCaching(t *testing.T) {
	t.Parallel()
	dist, wasmRaw, wasmBr := testDistFS(t)
	h := NewHandler(Options{Dist: dist})

	t.Run("brotli served directly with immutable cache", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/app.0123456789.wasm", nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate, br")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		res := w.Result()
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		if got := res.Header.Get("Content-Encoding"); got != "br" {
			t.Errorf("Content-Encoding = %q, want br", got)
		}
		if got := res.Header.Get("Content-Type"); got != "application/wasm" {
			t.Errorf("Content-Type = %q, want application/wasm", got)
		}
		if got := res.Header.Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("Vary = %q, want Accept-Encoding", got)
		}
		if got := res.Header.Get("Cache-Control"); got != immutableCache {
			t.Errorf("Cache-Control = %q, want %q", got, immutableCache)
		}
		if !bytes.Equal(body, wasmBr) {
			t.Errorf("body mismatch: got %d bytes, want %d brotli bytes", len(body), len(wasmBr))
		}
	})

	t.Run("gzip fallback decompresses brotli for plain LAN HTTP clients", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/app.0123456789.wasm", nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		res := w.Result()
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		if got := res.Header.Get("Content-Encoding"); got != "gzip" {
			t.Errorf("Content-Encoding = %q, want gzip", got)
		}
		if got := res.Header.Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("Vary = %q, want Accept-Encoding", got)
		}
		if got := res.Header.Get("Cache-Control"); got != immutableCache {
			t.Errorf("Cache-Control = %q, want %q", got, immutableCache)
		}
		gr, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		defer gr.Close()
		decoded, err := io.ReadAll(gr)
		if err != nil {
			t.Fatalf("read gzip: %v", err)
		}
		if !bytes.Equal(decoded, wasmRaw) {
			t.Errorf("decoded wasm = %q, want %q", decoded, wasmRaw)
		}
	})

	t.Run("identity fallback when no Accept-Encoding or br;q=0", func(t *testing.T) {
		t.Parallel()
		for _, ae := range []string{"", "br;q=0, gzip;q=0"} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/app.0123456789.wasm", nil)
			if ae != "" {
				req.Header.Set("Accept-Encoding", ae)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			res := w.Result()
			body, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("Accept-Encoding %q: status = %d, want 200", ae, res.StatusCode)
			}
			if got := res.Header.Get("Content-Encoding"); got != "" {
				t.Errorf("Accept-Encoding %q: Content-Encoding = %q, want empty", ae, got)
			}
			if !bytes.Equal(body, wasmRaw) {
				t.Errorf("Accept-Encoding %q: body = %q, want %q", ae, body, wasmRaw)
			}
		}
	})

	t.Run("unhashed manifest and nsgo.json use no-cache", func(t *testing.T) {
		t.Parallel()
		for _, p := range []string{"/nsgo.json", "/manifest.webmanifest"} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, p, nil)
			req.Header.Set("Accept-Encoding", "br")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			res := w.Result()
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s: status = %d, want 200", p, res.StatusCode)
			}
			if got := res.Header.Get("Cache-Control"); got != noCache {
				t.Errorf("%s: Cache-Control = %q, want %q", p, got, noCache)
			}
		}
	})

	t.Run("HEAD returns headers without body", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/nsgo.abcdef0123.js", nil)
		req.Header.Set("Accept-Encoding", "br")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		res := w.Result()
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || len(body) != 0 {
			t.Fatalf("HEAD status = %d, body len = %d; want 200, 0", res.StatusCode, len(body))
		}
		if got := res.Header.Get("Content-Encoding"); got != "br" {
			t.Errorf("HEAD Content-Encoding = %q, want br", got)
		}
	})
}

func TestWebShellRoutingAndFallbacks(t *testing.T) {
	t.Parallel()
	dist, _, _ := testDistFS(t)

	transcriptHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/transcript/transcript-embed-abc.js", "/transcript/assets/transcript-embed-Ab12Cd34.js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", immutableCache)
			_, _ = w.Write([]byte("transcript-ok"))
			return
		}
		http.NotFound(w, r)
	})
	assetsHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/assets/dex-favicon-32.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("favicon-ok"))
			return
		}
		http.NotFound(w, r)
	})

	h := NewHandler(Options{
		Dist:       dist,
		Transcript: transcriptHandler,
		Assets:     assetsHandler,
	})

	t.Run("SPA routes serve index.html with no-cache", func(t *testing.T) {
		t.Parallel()
		for _, route := range []string{"/", "/board", "/board/T-1", "/b/default", "/b/default/s/42", "/settings"} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, route, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			res := w.Result()
			body, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("%s: status = %d, want 200", route, res.StatusCode)
			}
			if got := res.Header.Get("Cache-Control"); got != noCache {
				t.Errorf("%s: Cache-Control = %q, want %q", route, got, noCache)
			}
			if !bytes.Contains(body, []byte("dex-nsgo")) {
				t.Errorf("%s: body %q does not contain index.html marker", route, body)
			}
		}
	})

	t.Run("missing static assets return 404 instead of index.html", func(t *testing.T) {
		t.Parallel()
		for _, missing := range []string{
			"/missing.wasm",
			"/chunk-old.0000000000.wasm",
			"/missing.js",
			"/missing.css",
			"/transcript/missing.js",
			"/assets/missing.png",
			"/.gitkeep",
		} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, missing, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			res := w.Result()
			_ = res.Body.Close()
			if res.StatusCode != http.StatusNotFound {
				t.Errorf("%s: status = %d, want 404 (Content-Type %q)", missing, res.StatusCode, res.Header.Get("Content-Type"))
			}
		}
	})

	t.Run("transcript and assets delegate to sub-handlers", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/transcript/transcript-embed-abc.js", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != "transcript-ok" {
			t.Fatalf("transcript delegate = %d %q, want 200 transcript-ok", w.Code, w.Body.String())
		}

		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/dex-favicon-32.png", nil)
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK || w2.Body.String() != "favicon-ok" {
			t.Fatalf("assets delegate = %d %q, want 200 favicon-ok", w2.Code, w2.Body.String())
		}
	})

	t.Run("transcript assets negotiate brotli and gzip compression", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/transcript/assets/transcript-embed-Ab12Cd34.js", nil)
		req.Header.Set("Accept-Encoding", "br, gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		res := w.Result()
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		if got := res.Header.Get("Content-Encoding"); got != "br" {
			t.Fatalf("Content-Encoding = %q, want br", got)
		}
		if got := res.Header.Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("Vary = %q, want Accept-Encoding", got)
		}
		if got := res.Header.Get("Cache-Control"); got != immutableCache {
			t.Errorf("Cache-Control = %q, want %q", got, immutableCache)
		}
		decoded, err := io.ReadAll(brotli.NewReader(res.Body))
		if err != nil {
			t.Fatalf("brotli decode: %v", err)
		}
		if string(decoded) != "transcript-ok" {
			t.Errorf("decoded = %q, want transcript-ok", decoded)
		}

		// Plain LAN HTTP fallback (gzip only).
		reqGz := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/transcript/assets/transcript-embed-Ab12Cd34.js", nil)
		reqGz.Header.Set("Accept-Encoding", "gzip")
		wGz := httptest.NewRecorder()
		h.ServeHTTP(wGz, reqGz)
		resGz := wGz.Result()
		defer resGz.Body.Close()
		if resGz.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("gzip Content-Encoding = %q, want gzip", resGz.Header.Get("Content-Encoding"))
		}
		gr, err := gzip.NewReader(resGz.Body)
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		defer gr.Close()
		decodedGz, err := io.ReadAll(gr)
		if err != nil {
			t.Fatalf("gzip read: %v", err)
		}
		if string(decodedGz) != "transcript-ok" {
			t.Errorf("gzip decoded = %q, want transcript-ok", decodedGz)
		}
	})
}

func TestHandlerFallbackWhenDistUnstaged(t *testing.T) {
	t.Parallel()
	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("legacy-fallback"))
	})

	t.Run("unstaged gitkeep-only dist falls back cleanly", func(t *testing.T) {
		t.Parallel()
		h := handlerForFS(fstest.MapFS{".gitkeep": {Data: nil}}, fallback, nil, nil)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != "legacy-fallback" {
			t.Fatalf("unstaged dist = %d %q, want 200 legacy-fallback", w.Code, w.Body.String())
		}
	})

	t.Run("staged dist serves NSGo shell instead of fallback", func(t *testing.T) {
		t.Parallel()
		dist, _, _ := testDistFS(t)
		h := handlerForFS(dist, fallback, nil, nil)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte("dex-nsgo")) {
			t.Fatalf("staged dist = %d %q, want 200 with dex-nsgo", w.Code, w.Body.String())
		}
	})

	t.Run("embedded Handler never panics in either build tag mode", func(t *testing.T) {
		t.Parallel()
		h := Handler(fallback, nil, nil)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("Handler(/) = %d, want 200", w.Code)
		}
		if !Enabled && w.Body.String() != "legacy-fallback" {
			t.Fatalf("legacy_web mode body = %q, want legacy-fallback", w.Body.String())
		}
	})
}
