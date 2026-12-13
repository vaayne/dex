package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/acpproc/acptest"
)

func TestUserUpdatesNpmInstalledAcpCli(t *testing.T) {
	t.Parallel()
	// writeFile creates a file and its directories.
	writeFile := func(t *testing.T, path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		// layout returns the npm root that holds node_modules, the --prefix that npm must get, and the global flag.
		layout func(dir string) (root, prefix, flag string)
	}{
		{"global install", func(dir string) (string, string, string) {
			return filepath.Join(dir, "prefix", "lib"), filepath.Join(dir, "prefix"), " --global"
		}},
		{"local prefix install", func(dir string) (string, string, string) {
			root := filepath.Join(dir, "adapters", "acme-1.0.0")
			return root, root, ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given an ACP CLI that npm installed, and an npm that reports version 1.2.0.
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root, prefix, flag := tc.layout(dir)
			pkg := filepath.Join(root, "node_modules", "@acme", "cli")
			writeFile(t, filepath.Join(pkg, "package.json"), `{"name":"@acme/cli","version":"1.0.0"}`, 0o600)
			// The CLI reports model "old". The version from npm reports model "new".
			probe := func(model string) string {
				return acptest.Probe(acptest.V2, `"result":{"sessionId":"discovery","configOptions":[{"configId":"model","category":"model","type":"select","options":[{"value":"`+model+`"}]}]}`)
			}
			writeFile(t, filepath.Join(pkg, "dist", "index.js"), probe("old"), 0o700)
			writeFile(t, filepath.Join(dir, "new-index.js"), probe("new"), 0o700)
			bin := filepath.Join(dir, "bin")
			if err := os.MkdirAll(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			command := filepath.Join(bin, "acme-acp")
			if err := os.Symlink(filepath.Join(pkg, "dist", "index.js"), command); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "npm.log")
			writeFile(t, filepath.Join(bin, "npm"), `#!/bin/sh
printf '%s\n' "$*" >> '`+log+`'
case "$1" in
view) echo 1.2.0 ;;
install) printf '{"name":"@acme/cli","version":"1.2.0"}' > '`+filepath.Join(pkg, "package.json")+`'
  cp '`+filepath.Join(dir, "new-index.js")+`' '`+filepath.Join(pkg, "dist", "index.js")+`' ;;
esac
`, 0o700)
			catalog := newCatalog(false, "")
			catalog.hostEnv = newToolEnv(t.TempDir(), map[string]string{"PATH": bin + ":/usr/bin:/bin"}, nil)
			t.Cleanup(func() { _ = catalog.Close() })
			providers := []ProviderSettings{{ID: "acme", API: "acp", Command: command, Args: "acp"}}
			configure := func() {
				t.Helper()
				op, err := catalog.ConfigureAsync(t.Context(), providers)
				if err != nil {
					t.Fatal(err)
				}
				if failures, err := op.Wait(t.Context()); err != nil || len(failures) != 0 {
					t.Fatalf("discovery: %v, %v", failures, err)
				}
			}
			configure()

			// When the Owner opens the providers page, Dex offers the update.
			status, err := catalog.ACPUpdateStatus(t.Context(), "acme")
			if err != nil || status != (ACPUpdate{Supported: true, Package: "@acme/cli", Current: "1.0.0", Latest: "1.2.0", Available: true}) {
				t.Fatalf("status before update = %+v, %v", status, err)
			}

			// And the Owner selects Update.
			if err := catalog.UpdateACP(t.Context(), "acme"); err != nil {
				t.Fatal(err)
			}

			// Then npm installs the latest version in the same place, the models
			// come from the new version, and no update remains.
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if want := "install --prefix " + prefix + " --no-fund --no-audit @acme/cli@latest" + flag; !strings.Contains(string(raw), want+"\n") {
				t.Fatalf("npm calls:\n%s\nwant %q", raw, want)
			}
			configure()
			models, err := catalog.Available(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(models, func(m ModelInfo) bool { return m.Provider == "acme" && m.ID == "new" }) {
				t.Fatalf("models after update: %+v", models)
			}
			status, err = catalog.ACPUpdateStatus(t.Context(), "acme")
			if err != nil || status.Current != "1.2.0" || status.Available {
				t.Fatalf("status after update = %+v, %v", status, err)
			}
		})
	}

	for _, tc := range []struct {
		name string
		// command creates the CLI command in dir.
		command func(t *testing.T, dir string) string
	}{
		{"CLI that npm did not install", func(t *testing.T, dir string) string {
			program := filepath.Join(dir, "agy")
			writeFile(t, program, "#!/bin/sh\nexit 1\n", 0o700)
			return program
		}},
		// npx picks the package to run from its arguments, so its own package is npm.
		{"package runner such as npx", func(t *testing.T, dir string) string {
			pkg := filepath.Join(dir, "lib", "node_modules", "npm")
			writeFile(t, filepath.Join(pkg, "package.json"), `{"name":"npm","version":"11.0.0"}`, 0o600)
			writeFile(t, filepath.Join(pkg, "bin", "npx-cli.js"), "#!/bin/sh\nexit 1\n", 0o700)
			program := filepath.Join(dir, "npx")
			if err := os.Symlink(filepath.Join(pkg, "bin", "npx-cli.js"), program); err != nil {
				t.Fatal(err)
			}
			return program
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			catalog := newCatalog(false, "")
			t.Cleanup(func() { _ = catalog.Close() })
			op, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "cli", API: "acp", Command: tc.command(t, dir), Args: "@acme/cli"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := op.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			if status, err := catalog.ACPUpdateStatus(t.Context(), "cli"); err != nil || status.Supported {
				t.Fatalf("status = %+v, %v; want unsupported", status, err)
			}
			if err := catalog.UpdateACP(t.Context(), "cli"); err == nil {
				t.Fatal("an unsupported CLI must not update")
			}
		})
	}
}
