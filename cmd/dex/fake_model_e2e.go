//go:build dex_e2e

package main

import (
	"os"
	"path/filepath"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/runner/runnertest"
)

func dispatchTestRunner() { runnertest.DispatchHelperMain() }

// Test builds use the native runtime with its faux provider.
func testFakeModel() bool { return true }

// Test builds keep the explicit tool environment, so a developer's shell cannot change a test.
func configureHostEnv(cfg *app.Config, environ []string) {
	// The browser fixture server also handles Feishu registration and WeChat login.
	cfg.FeishuAPIURL = cfg.TelegramAPIURL
	cfg.FeishuAccountsURL = cfg.TelegramAPIURL
	cfg.WechatAPIURL = cfg.TelegramAPIURL
	cfg.ToolEnv = app.ToolEnv(environ)
	if dir := os.Getenv("DEX_E2E_SSH_STATE_DIR"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			panic(err)
		}
		ssh, err := runnertest.PrepareFakeSSH(abs)
		if err != nil {
			panic(err)
		}
		cfg.SSHProgram = ssh.SSHProgram
	}
	if script := os.Getenv("DEX_E2E_OAR_SCRIPT"); script != "" {
		abs, err := filepath.Abs(script)
		if err != nil {
			panic(err)
		}
		cfg.DexOARScript = abs
	}
}
