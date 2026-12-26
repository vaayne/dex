//go:build nsgo_web

package webshell

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var files embed.FS

// Enabled reports whether this binary embeds the NSGo Web shell.
const Enabled = true

// Handler serves the NSGo Web shell when built with -tags nsgo_web.
// If apps/web/shell/dist has not been staged yet, it falls back to fallback.
func Handler(fallback, transcript, assets http.Handler) http.Handler {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		if _, brErr := fs.Stat(sub, "index.html.br"); brErr != nil && fallback != nil {
			return fallback
		}
	}
	return NewHandler(Options{
		Dist:       sub,
		Transcript: transcript,
		Assets:     assets,
	})
}
