//go:build !legacy_web

package webshell

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var files embed.FS

// Enabled reports whether this binary serves the NSGo Web shell by default.
const Enabled = true

// Handler serves the NSGo Web shell from apps/web/shell/dist when staged.
// When dist/ contains only .gitkeep (such as an unbuilt checkout during tests),
// it falls back to fallback so callers never fail on startup.
func Handler(fallback, transcript, assets http.Handler) http.Handler {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	return handlerForFS(sub, fallback, transcript, assets)
}
