//go:build dex_e2e

package main

import "github.com/recally-io/dex/internal/app"

// Test builds use the native runtime with its faux provider.
func testFakeModel() bool { return true }

// Test builds keep the explicit tool environment, so a developer's shell cannot change a test.
func configureHostEnv(cfg *app.Config, environ []string) {
	cfg.ToolEnv = app.ToolEnv(environ)
}
