// Package web serves the embedded web UI.
package web

import (
	"cmp"
	"embed"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

//go:embed dist/index.html dist/assets/*
var files embed.FS

// BotAvatar returns the image that the web UI uses for this Bot.
func BotAvatar(id, name string) []byte {
	path := "dist/assets/dex-avatar.png"
	if id != "default" {
		// Keep the order in sync with src/components/bot-avatar.tsx.
		mascots := [...]string{
			"cat", "dog", "fox", "bear", "panda", "red-panda", "rabbit", "owl",
			"penguin", "frog", "koala", "capybara", "axolotl", "raccoon", "hamster", "hedgehog",
			"octopus", "duck", "robot", "corgi", "polar-bear", "dolphin", "parrot", "cloud",
		}
		hash := 0
		for _, r := range cmp.Or(id, name) {
			hash = (hash*31 + int(r)) % len(mascots)
		}
		path = "dist/assets/bots/" + mascots[hash] + ".webp"
	}
	data, err := files.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

// SPAIndexHeader identifies the embedded index to the native local bridge.
const SPAIndexHeader = "X-Dex-Spa-Index"

// Handler serves build assets and the index page for client routes.
func Handler() http.Handler {
	assets, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	server := assetHandler(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			server.ServeHTTP(w, r)
			return
		}
		page, err := files.ReadFile("dist/index.html")
		if err != nil {
			panic(err)
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(SPAIndexHeader, "1")
		w.Header().Add("Vary", "User-Agent")
		frame := "'none'"
		if slices.Contains(strings.Fields(r.UserAgent()), "DexHtmlPreview/2") {
			frame = "dex-artifact:"
		}
		w.Header().Set("Content-Security-Policy", "frame-src "+frame+"; object-src 'none'; frame-ancestors 'none'")
		_, _ = w.Write(page)
	})
}

// Vite puts its hashed output directly in assets/. Public assets must use other names.
var hashedAsset = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8}\.(js|css|woff2)$`)

func assetHandler(assets fs.FS) http.Handler {
	server := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && hashedAsset.MatchString(r.URL.Path) {
			if info, err := fs.Stat(assets, r.URL.Path[1:]); err == nil && info.Mode().IsRegular() {
				w = assetResponse{ResponseWriter: w}
			}
		}
		server.ServeHTTP(w, r)
	})
}

type assetResponse struct{ http.ResponseWriter }

func (w assetResponse) WriteHeader(status int) {
	if status == http.StatusOK || status == http.StatusPartialContent {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.ResponseWriter.WriteHeader(status)
}
