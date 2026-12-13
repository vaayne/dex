package app_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/recally-io/dex/internal/acpproc/acptest"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/runner/outbound"
)

func TestUserUpdatesAcpCliOnAMachine(t *testing.T) {
	t.Parallel()
	// Given an ACP CLI that npm installed globally on a Machine, and an npm on
	// the login PATH of the Machine that reports version 1.2.0.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	probe := func(model string) string {
		return acptest.Probe(acptest.V2, `"result":{"sessionId":"discovery","configOptions":[{"configId":"model","category":"model","type":"select","options":[{"value":"`+model+`"}]}]}`)
	}
	prefix := filepath.Join(m.state, "npm-global")
	pkg := filepath.Join(prefix, "lib", "node_modules", "@acme", "cli")
	write(filepath.Join(pkg, "package.json"), `{"name":"@acme/cli","version":"1.0.0"}`, 0o600)
	write(filepath.Join(pkg, "dist", "index.js"), probe("old"), 0o700)
	write(filepath.Join(m.state, "new-index.js"), probe("new"), 0o700)
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../lib/node_modules/@acme/cli/dist/index.js", filepath.Join(prefix, "bin", "acme-acp")); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(m.state, "npm.log")
	tools := filepath.Join(m.state, "tools")
	write(filepath.Join(tools, "npm"), `#!/bin/sh
printf '%s\n' "$*" >> '`+log+`'
case "$1" in
view) echo 1.2.0 ;;
install) printf '{"name":"@acme/cli","version":"1.2.0"}' > '`+filepath.Join(pkg, "package.json")+`'
  cp '`+filepath.Join(m.state, "new-index.js")+`' '`+filepath.Join(pkg, "dist", "index.js")+`' ;;
esac
`, 0o700)
	loginPath := tools + ":" + filepath.Join(prefix, "bin") + ":/usr/bin:/bin"
	ws, err := m.dial(d, m.token)
	if err != nil {
		t.Fatal(err)
	}
	m.ws, m.done = ws, make(chan struct{})
	go func(done chan struct{}) {
		defer close(done)
		local := node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: filepath.Join(m.state, "workspace"), ShellEnv: map[string]string{"PATH": loginPath}})
		_ = outbound.ServeWithInfo(t.Context(), ws, local, outbound.Ready{AcpHostKey: "fixture-host"}, loginPath)
	}(m.done)
	m.waitOnline(d, true)
	var saved api.Provider
	d.must(t, http.MethodPut, acpSettingsPath, map[string]string{"api": "acp", "command": "acme-acp", "args": "acp", "runnerId": m.envID}, &saved)
	if saved.Error != nil || !slices.Contains(d.models(t), acpProviderID+"/old") {
		t.Fatalf("saved provider: %+v, models: %v", saved, d.models(t))
	}

	// When the Owner opens the providers page, Dex offers the update.
	var status api.ProviderUpdate
	d.must(t, http.MethodGet, acpSettingsPath+"/update", nil, &status)
	if status != (api.ProviderUpdate{Supported: true, Package: "@acme/cli", Current: "1.0.0", Latest: "1.2.0", Available: true}) {
		t.Fatalf("status before update: %+v", status)
	}

	// And the Owner selects Update.
	d.must(t, http.MethodPost, acpSettingsPath+"/update", nil, &status)

	// Then npm on the Machine installs the latest version in the same prefix,
	// and the provider lists the models of the new version.
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if want := "install --prefix " + prefix + " --no-fund --no-audit @acme/cli@latest --global\n"; !strings.Contains(string(raw), want) {
		t.Fatalf("npm calls on the Machine:\n%s\nwant %q", raw, want)
	}
	if status.Current != "1.2.0" || status.Available {
		t.Fatalf("status after update: %+v", status)
	}
	if models := d.models(t); !slices.Contains(models, acpProviderID+"/new") || slices.Contains(models, acpProviderID+"/old") {
		t.Fatalf("models after update: %v", models)
	}
}
