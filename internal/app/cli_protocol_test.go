package app_test

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
)

func writeDexOARNode(t *testing.T, script string, env map[string]string) string {
	t.Helper()
	realNode, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node not available: %v", err)
	}
	binDir := t.TempDir()
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n  echo v24.14.1\n  exit 0\nfi\n")
	for k, v := range env {
		fmt.Fprintf(&b, "export %s=%s\n", k, quote(v))
	}
	fmt.Fprintf(&b, "exec %s %s\n", quote(realNode), quote(script))
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(b.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func registerCLIProvider(t *testing.T, d *dex) {
	t.Helper()
	script := filepath.Join(t.TempDir(), "dexoar.mjs")
	if err := os.WriteFile(script, []byte(dexoarFixtureScript), 0o600); err != nil {
		t.Fatal(err)
	}
	d.app.SetDexOARScript(script)
	d.must(t, http.MethodPut, "/api/settings/providers/"+cliProviderID, map[string]string{"api": "oar", "args": "demo"}, nil)
}

func readCLIBinding(t *testing.T, d *dex, id int64) sqlc.CliBinding {
	t.Helper()
	b, err := sqlc.New(sessionDB(t, d)).GetCliBinding(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
