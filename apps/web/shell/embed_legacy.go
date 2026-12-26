//go:build legacy_web

package webshell

import "net/http"

// Enabled reports whether this binary serves the NSGo Web shell by default.
const Enabled = false

// Handler returns fallback unchanged when built with -tags legacy_web.
func Handler(fallback, _, _ http.Handler) http.Handler {
	return fallback
}
