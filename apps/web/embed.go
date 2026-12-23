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

// BotMascots are the built-in Bot avatar images. Keep the order in sync with
// src/components/bot-avatar.tsx and internal/bot/avatar.go.
var BotMascots = []string{
	"cat", "dog", "fox", "bear", "panda", "red-panda", "rabbit", "owl",
	"penguin", "frog", "koala", "capybara", "axolotl", "raccoon", "hamster", "hedgehog",
	"octopus", "duck", "robot", "corgi", "polar-bear", "dolphin", "parrot", "cloud",
}

// BotAvatar returns the image that the web UI uses for this Bot.
func BotAvatar(id, name string) []byte {
	return BotAvatarFor(id, name, "", nil)
}

// BotAvatarFor returns the avatar image for a stored avatar value: an uploaded
// image when uploaded bytes are given for "upload", a built-in mascot for
// "mascot:<name>", and otherwise the default — the teapot for the default Bot
// and the mascot picked by hashing the Bot ID for every other Bot.
func BotAvatarFor(id, name, avatar string, uploaded []byte) []byte {
	if avatar == "upload" && len(uploaded) > 0 {
		return uploaded
	}
	path := "dist/assets/dex-avatar.png"
	if mascot, ok := strings.CutPrefix(avatar, "mascot:"); ok && slices.Contains(BotMascots, mascot) {
		path = "dist/assets/bots/" + mascot + ".webp"
	} else if id != "default" {
		hash := 0
		for _, r := range cmp.Or(id, name) {
			hash = (hash*31 + int(r)) % len(BotMascots)
		}
		path = "dist/assets/bots/" + BotMascots[hash] + ".webp"
	}
	data, err := files.ReadFile(path)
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

// Vite puts its hashed output directly in assets/. Public assets must use other names.
var (
	hashedAsset      = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8}\.(js|css|woff2)$`)
	publicImageAsset = regexp.MustCompile(`^/assets/(?:bots/[a-z0-9-]+\.webp|dex-[a-z0-9-]+\.png)$`)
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
