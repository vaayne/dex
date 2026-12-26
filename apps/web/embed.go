// Package web serves the embedded web UI and keep-alive Web Surface assets.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"regexp"
	"strings"

	"github.com/vaayne/dex/internal/bot"
)

//go:embed dist/index.html dist/assets/*
var files embed.FS

//go:embed dist-transcript/transcript-embed.html dist-transcript/manifest.json dist-transcript/assets/*
var transcriptFiles embed.FS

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

// TranscriptFS returns the embedded dist-transcript filesystem rooted at dist-transcript/.
func TranscriptFS() fs.FS {
	sub, err := fs.Sub(transcriptFiles, "dist-transcript")
	if err != nil {
		panic(err)
	}
	return sub
}

// TranscriptManifest returns the Vite manifest.json emitted by vite.transcript.config.ts.
func TranscriptManifest() ([]byte, error) {
	return transcriptFiles.ReadFile("dist-transcript/manifest.json")
}

// TranscriptHandler serves the keep-alive Web Surface bundle mounted at /transcript/.
func TranscriptHandler() http.Handler {
	sub := TranscriptFS()
	assets := assetHandler(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel, ok := strings.CutPrefix(r.URL.Path, "/transcript")
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch rel {
		case "", "/", "/transcript-embed.html":
			page, err := transcriptFiles.ReadFile("dist-transcript/transcript-embed.html")
			if err != nil {
				panic(err)
			}
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
			return
		case "/manifest.json":
			manifest, err := TranscriptManifest()
			if err != nil {
				panic(err)
			}
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(manifest)
			return
		}
		if strings.HasPrefix(rel, "/assets/") {
			req := r.Clone(r.Context())
			req.URL = r.URL.Clone()
			req.URL.Path = rel
			assets.ServeHTTP(w, req)
			return
		}
		http.NotFound(w, r)
	})
}

// Handler serves build assets, /transcript/* surface assets, and the index page for client routes.
func Handler() http.Handler {
	assets, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	server := assetHandler(assets)
	transcript := TranscriptHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/transcript" || strings.HasPrefix(r.URL.Path, "/transcript/") {
			transcript.ServeHTTP(w, r)
			return
		}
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
