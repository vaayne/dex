//go:build dex_e2e

package main

import (
	"context"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/internal/runner/runnertest"
	"github.com/vaayne/dex/plugins/email"
)

func dispatchTestRunner() { runnertest.DispatchHelperMain() }

// Test builds use the native runtime with its faux provider.
func testFakeModel() bool { return true }

// Test builds keep the explicit tool environment, so a developer's shell cannot change a test.
func configureHostEnv(cfg *app.Config, environ []string) {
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
	if caPath := os.Getenv("DEX_E2E_MAIL_CA"); caPath != "" {
		pem, err := os.ReadFile(caPath)
		if err != nil {
			panic(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			panic("invalid DEX_E2E_MAIL_CA certificate")
		}
		network := email.Network{
			Roots: roots,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				_, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			},
		}
		cfg.BuiltinPlugins = append(pluginhost.ScriptBuiltins(), pluginhost.Builtin{Native: email.New(network)})
	}
}
