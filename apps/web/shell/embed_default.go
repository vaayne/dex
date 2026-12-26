//go:build !nsgo_web

package webshell

import "net/http"

// Enabled reports whether this binary embeds the NSGo Web shell.
const Enabled = false

// Handler returns fallback unchanged when built without -tags nsgo_web.
func Handler(fallback, _, _ http.Handler) http.Handler {
	return fallback
}
