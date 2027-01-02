// Package web serves the embedded web UI.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"regexp"
	"strings"

	"github.com/vaayne/dex/internal/bot"
)

//go:embed dist/index.html dist/shell.html dist/assets/*
var files embed.FS

// BotAvatar returns the static PNG fallback image for this Bot.
func BotAvatar(id, name string) []byte {
	return BotAvatarFor(id, name, "", nil)
}

// BotAvatarFor returns the avatar image for a stored avatar value: uploaded bytes
// when given for "upload", otherwise a static PNG fallback rendered from the
// Bot's resolved Bloub avatar specification.
func BotAvatarFor(id, name, avatar string, uploaded []byte) []byte {
	if avatar == bot.AvatarUpload && len(uploaded) > 0 {
		return uploaded
	}
	spec := bot.ResolveBloubAvatar(id, name, avatar)
	data, err := bot.RenderBloubPNG(spec, 64)
	if err != nil {
		return nil
	}
	return data
}

// Handler serves build assets and the index page for client routes.
func Handler() http.Handler {
	assets, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	server := assetHandler(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			// Minimal hosts may have no MIME database for web manifests.
			if r.URL.Path == "/assets/manifest.webmanifest" {
				w.Header().Set("Content-Type", "application/manifest+json")
				w.Header().Set("Cache-Control", "no-cache")
			}
			server.ServeHTTP(w, r)
			return
		}
		page, err := files.ReadFile("dist/index.html")
		if err != nil {
			panic(err)
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
}

// ShellCSP keeps the local workspace access WebView strictly offline and isolated.
const ShellCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// ShellHandler serves only the offline shell HTML entry and static build assets.
// It refuses mutating methods, API paths, and arbitrary client-route fallbacks.
func ShellHandler() http.Handler {
	assets, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	server := assetHandler(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", ShellCSP)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			server.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/" && r.URL.Path != "/shell.html" {
			http.NotFound(w, r)
			return
		}
		page, err := files.ReadFile("dist/shell.html")
		if err != nil {
			panic(err)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(page)
		}
	})
}

// Vite puts its hashed output directly in assets/. Public assets must use other names.
var (
	hashedAsset      = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8}\.(js|css|woff2|webp)$`)
	publicImageAsset = regexp.MustCompile(`^/assets/dex-[a-z0-9-]+\.png$`)
)

func assetHandler(assets fs.FS) http.Handler {
	server := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			var cacheControl string
			switch {
			case hashedAsset.MatchString(r.URL.Path):
				cacheControl = "public, max-age=31536000, immutable"
			case publicImageAsset.MatchString(r.URL.Path):
				cacheControl = "public, max-age=86400"
			}
			if cacheControl != "" {
				if info, err := fs.Stat(assets, r.URL.Path[1:]); err == nil && info.Mode().IsRegular() {
					w = assetResponse{ResponseWriter: w, cacheControl: cacheControl}
				}
			}
		}
		server.ServeHTTP(w, r)
	})
}

type assetResponse struct {
	http.ResponseWriter
	cacheControl string
}

func (w assetResponse) WriteHeader(status int) {
	if status == http.StatusOK || status == http.StatusPartialContent {
		w.Header().Set("Cache-Control", w.cacheControl)
	}
	w.ResponseWriter.WriteHeader(status)
}
