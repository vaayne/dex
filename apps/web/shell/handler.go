// Package webshell serves the embedded NSGo WebAssembly shell alongside the
// keep-alive React Web Surface (/transcript/) and shared public assets.
//
// It embeds only built static files (zero Go import of apps/native or nsgo) and
// is imported only by cmd/dex, never by apps/native/internal/inapp.
package webshell

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

const (
	immutableCache = "public, max-age=31536000, immutable"
	noCache        = "no-cache"
)

// Options configures the static NSGo web shell handler.
type Options struct {
	// Dist holds staged NSGo web output (index.html, nsgo.json, *.wasm.br, *.js.br, etc.).
	Dist fs.FS
	// Transcript serves /transcript/* (the keep-alive React Web Surface).
	Transcript http.Handler
	// Assets serves /assets/* (shared public images and legacy assets during cutover).
	Assets http.Handler
}

// NSGo names release assets with a 10-hex SHA-256 prefix before the extension
// (e.g. app.0123456789.wasm, chunk-board.abcdef0123.wasm, nsgo.0123456789.js).
var hashedNSGoAsset = regexp.MustCompile(`\.[0-9a-f]{10}\.[A-Za-z0-9]+$`)

var staticAssetExts = map[string]bool{
	".br":          true,
	".brotli":      true,
	".css":         true,
	".gz":          true,
	".gzip":        true,
	".ico":         true,
	".jpeg":        true,
	".jpg":         true,
	".js":          true,
	".json":        true,
	".map":         true,
	".mjs":         true,
	".nsgd":        true,
	".png":         true,
	".svg":         true,
	".ttf":         true,
	".wasm":        true,
	".webmanifest": true,
	".webp":        true,
	".woff":        true,
	".woff2":       true,
}

// handlerForFS serves dist via NewHandler when index.html (or index.html.br)
// is staged, and otherwise falls back to fallback so unbuilt checkouts remain
// runnable for go test and legacy E2E suites.
func handlerForFS(dist fs.FS, fallback, transcript, assets http.Handler) http.Handler {
	if _, err := fs.Stat(dist, "index.html"); err != nil {
		if _, brErr := fs.Stat(dist, "index.html.br"); brErr != nil && fallback != nil {
			return fallback
		}
	}
	return NewHandler(Options{
		Dist:       dist,
		Transcript: transcript,
		Assets:     assets,
	})
}

// NewHandler serves the staged NSGo web shell with brotli/gzip/identity
// negotiation, immutable caching for hashed assets, strict 404 for missing
// static files, and SPA fallback to index.html for client routes.
func NewHandler(opts Options) http.Handler {
	transcript := opts.Transcript
	if transcript != nil {
		transcript = compressTranscriptAssets(transcript)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean("/" + r.URL.Path)

		if cleanPath == "/transcript" || strings.HasPrefix(cleanPath, "/transcript/") {
			if transcript != nil {
				transcript.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
			return
		}

		if strings.HasPrefix(cleanPath, "/assets/") {
			if opts.Assets != nil {
				opts.Assets.ServeHTTP(w, r)
				return
			}
			if opts.Dist != nil && serveFromDist(w, r, opts.Dist, strings.TrimPrefix(cleanPath, "/")) {
				return
			}
			http.NotFound(w, r)
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		if opts.Dist == nil {
			http.NotFound(w, r)
			return
		}

		rel := strings.TrimPrefix(cleanPath, "/")
		if rel != "" {
			if isHiddenPath(rel) {
				http.NotFound(w, r)
				return
			}
			if serveFromDist(w, r, opts.Dist, rel) {
				return
			}
			// Never return index.html for missing JS/CSS/Wasm/asset requests:
			// nsgo.js checks for text/html to detect stale chunk mismatches.
			if hasStaticAssetExtension(rel) {
				http.NotFound(w, r)
				return
			}
		}

		if !serveFromDist(w, r, opts.Dist, "index.html") {
			http.NotFound(w, r)
		}
	})
}

func isHiddenPath(rel string) bool {
	for seg := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func hasStaticAssetExtension(rel string) bool {
	return staticAssetExts[strings.ToLower(path.Ext(rel))]
}

func serveFromDist(w http.ResponseWriter, r *http.Request, dist fs.FS, rel string) bool {
	if brData, ok := readRegularFile(dist, rel+".br"); ok {
		serveBrotliAsset(w, r, rel, brData)
		return true
	}
	if rawData, ok := readRegularFile(dist, rel); ok {
		serveRawAsset(w, r, rel, rawData)
		return true
	}
	return false
}

func readRegularFile(dist fs.FS, name string) ([]byte, bool) {
	info, err := fs.Stat(dist, name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := fs.ReadFile(dist, name)
	if err != nil {
		return nil, false
	}
	return data, true
}

func serveBrotliAsset(w http.ResponseWriter, r *http.Request, rel string, brData []byte) {
	h := w.Header()
	h.Set("Content-Type", contentTypeFor(rel))
	h.Set("Vary", "Accept-Encoding")
	if cc := cacheControlFor(rel); cc != "" {
		h.Set("Cache-Control", cc)
	}

	ae := r.Header.Get("Accept-Encoding")
	switch {
	case acceptsEncoding(ae, "br"):
		h.Set("Content-Encoding", "br")
		h.Set("Content-Length", strconv.Itoa(len(brData)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(brData) //nolint:gosec // G705: serves static embedded build assets from Dist fs.FS.
	case acceptsEncoding(ae, "gzip"):
		h.Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		gw := gzip.NewWriter(w)
		_, _ = io.Copy(gw, brotli.NewReader(bytes.NewReader(brData)))
		_ = gw.Close()
	default:
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = io.Copy(w, brotli.NewReader(bytes.NewReader(brData)))
	}
}

func serveRawAsset(w http.ResponseWriter, r *http.Request, rel string, data []byte) {
	h := w.Header()
	h.Set("Content-Type", contentTypeFor(rel))
	h.Set("Content-Length", strconv.Itoa(len(data)))
	if cc := cacheControlFor(rel); cc != "" {
		h.Set("Cache-Control", cc)
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data) //nolint:gosec // G705: serves static embedded build assets from Dist fs.FS.
}

func cacheControlFor(rel string) string {
	switch path.Base(rel) {
	case "index.html", "nsgo.json", "manifest.webmanifest", "sw.js", "offline.js":
		return noCache
	}
	if hashedNSGoAsset.MatchString(rel) {
		return immutableCache
	}
	return noCache
}

func contentTypeFor(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".wasm":
		return "application/wasm"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".webmanifest":
		return "application/manifest+json"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".woff2":
		return "font/woff2"
	case ".nsgd":
		return "application/octet-stream"
	}
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// acceptsEncoding reports whether an HTTP Accept-Encoding header permits enc
// with a positive quality weight.
func acceptsEncoding(header, enc string) bool {
	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		token, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(token), enc) {
			continue
		}
		q := 1.0
		for param := range strings.SplitSeq(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil {
					q = 0
				} else {
					q = parsed
				}
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

type cachedAsset struct {
	contentType  string
	cacheControl string
	body         []byte
}

// compressTranscriptAssets negotiates br/gzip compression for hashed JS/CSS
// assets under /transcript/assets/ without altering HTML, fonts, or error
// responses, caching compressed bytes per (path, encoding) to avoid repeated
// compression work.
func compressTranscriptAssets(next http.Handler) http.Handler {
	var (
		mu    sync.RWMutex
		cache = make(map[string]cachedAsset)
	)
	const maxCachedEntries = 64

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !isCompressibleTranscriptAsset(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		ae := r.Header.Get("Accept-Encoding")
		enc := ""
		switch {
		case acceptsEncoding(ae, "br"):
			enc = "br"
		case acceptsEncoding(ae, "gzip"):
			enc = "gzip"
		default:
			next.ServeHTTP(w, r)
			return
		}

		key := enc + ":" + r.URL.Path
		mu.RLock()
		hit, ok := cache[key]
		mu.RUnlock()
		if ok {
			writeCompressedAsset(w, enc, hit)
			return
		}

		rec := &bufferResponseWriter{header: make(http.Header)}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		if rec.status != http.StatusOK || rec.header.Get("Content-Encoding") != "" {
			copyHeaders(w.Header(), rec.header)
			w.WriteHeader(rec.status)
			_, _ = w.Write(rec.body.Bytes()) //nolint:gosec // G705: proxies static transcript handler response.
			return
		}

		compressed, err := compressBytes(rec.body.Bytes(), enc)
		if err != nil {
			copyHeaders(w.Header(), rec.header)
			w.WriteHeader(rec.status)
			_, _ = w.Write(rec.body.Bytes()) //nolint:gosec // G705: proxies static transcript handler response.
			return
		}

		entry := cachedAsset{
			contentType:  rec.header.Get("Content-Type"),
			cacheControl: rec.header.Get("Cache-Control"),
			body:         compressed,
		}
		if strings.Contains(entry.cacheControl, "immutable") {
			mu.Lock()
			if len(cache) < maxCachedEntries {
				cache[key] = entry
			}
			mu.Unlock()
		}
		writeCompressedAsset(w, enc, entry)
	})
}

func isCompressibleTranscriptAsset(p string) bool {
	if !strings.HasPrefix(p, "/transcript/assets/") {
		return false
	}
	ext := strings.ToLower(path.Ext(p))
	return ext == ".js" || ext == ".mjs" || ext == ".css"
}

func compressBytes(raw []byte, enc string) ([]byte, error) {
	var buf bytes.Buffer
	var w io.WriteCloser
	switch enc {
	case "br":
		w = brotli.NewWriterLevel(&buf, 5)
	case "gzip":
		var err error
		w, err = gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
		if err != nil {
			return nil, err
		}
	default:
		return raw, nil
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCompressedAsset(w http.ResponseWriter, enc string, asset cachedAsset) {
	h := w.Header()
	if asset.contentType != "" {
		h.Set("Content-Type", asset.contentType)
	}
	if asset.cacheControl != "" {
		h.Set("Cache-Control", asset.cacheControl)
	}
	h.Set("Content-Encoding", enc)
	h.Set("Vary", "Accept-Encoding")
	h.Set("Content-Length", strconv.Itoa(len(asset.body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(asset.body) //nolint:gosec // G705: serves compressed static transcript JS/CSS bytes.
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		dst[k] = append([]string(nil), vals...)
	}
}

type bufferResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferResponseWriter) Header() http.Header { return b.header }

func (b *bufferResponseWriter) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *bufferResponseWriter) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}
