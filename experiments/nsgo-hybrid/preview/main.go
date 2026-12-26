package main

import (
	"flag"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func findDefaultWebDir() string {
	matches, _ := filepath.Glob("experiments/nsgo-hybrid/dist/*-web")
	if len(matches) > 0 {
		return matches[len(matches)-1]
	}
	return "experiments/nsgo-hybrid/dist/web"
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19587", "listen address")
	apiTarget := flag.String("api", "http://127.0.0.1:18787", "Dex API server URL")
	webDir := flag.String("web", findDefaultWebDir(), "NSGo web dist directory")
	transcriptDir := flag.String("transcript", "experiments/nsgo-hybrid/public/transcript", "transcript embed dist directory")
	flag.Parse()

	_ = mime.AddExtensionType(".js", "application/javascript")
	_ = mime.AddExtensionType(".mjs", "application/javascript")
	_ = mime.AddExtensionType(".css", "text/css; charset=utf-8")
	_ = mime.AddExtensionType(".wasm", "application/wasm")
	_ = mime.AddExtensionType(".woff2", "font/woff2")

	targetURL, err := url.Parse(*apiTarget)
	if err != nil {
		log.Fatalf("invalid -api URL: %v", err)
	}
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	// Flush immediately so SSE streams (/api/events/stream, /events) do not buffer.
	proxy.FlushInterval = -1

	webRoot := os.DirFS(*webDir)
	webFS := http.FileServerFS(webRoot)
	transcriptFS := http.StripPrefix("/transcript/", http.FileServer(http.Dir(*transcriptDir)))

	mux := http.NewServeMux()
	mux.Handle("/api/", proxy)
	mux.Handle("/transcript/", transcriptFS)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+r.URL.Path)), "/")
		if rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
			if info, err := fs.Stat(webRoot, rel); err == nil && !info.IsDir() {
				// Negotiate precompressed .br/.gz when serving raw .wasm.
				if strings.HasSuffix(rel, ".wasm") {
					ae := r.Header.Get("Accept-Encoding")
					if strings.Contains(ae, "br") {
						if data, err := fs.ReadFile(webRoot, rel+".br"); err == nil {
							w.Header().Set("Content-Type", "application/wasm")
							w.Header().Set("Content-Encoding", "br")
							w.Header().Set("Vary", "Accept-Encoding")
							_, _ = w.Write(data) //nolint:gosec // G705: serves static application/wasm bytes from local dist dir
							return
						}
					}
					if strings.Contains(ae, "gzip") {
						if data, err := fs.ReadFile(webRoot, rel+".gz"); err == nil {
							w.Header().Set("Content-Type", "application/wasm")
							w.Header().Set("Content-Encoding", "gzip")
							w.Header().Set("Vary", "Accept-Encoding")
							_, _ = w.Write(data) //nolint:gosec // G705: serves static application/wasm bytes from local dist dir
							return
						}
					}
				}
				webFS.ServeHTTP(w, r)
				return
			}
		}
		// SPA fallback for /board, /b/<botId>, /b/<botId>/s/<sessionId>
		indexPath := filepath.Join(*webDir, "index.html")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, indexPath)
	})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.Path) //nolint:gosec // G706: local preview request logging
		mux.ServeHTTP(w, r)
	})

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("nsgo-hybrid preview listening on http://%s (web=%s, api=%s)", *addr, *webDir, *apiTarget)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
