//go:build !dex_e2e

package main

import "github.com/recally-io/dex/internal/app"

func testFakeModel() bool { return false }

func testTelegramAPI() (string, func()) { return "", func() {} }

func testCatalogAPI() (string, func()) { return "", func() {} }

func configureHostEnv(cfg *app.Config, environ []string) {
	app.ApplyHostEnv(cfg, environ)
}
func dispatchTestRunner() {}
