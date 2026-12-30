package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUserSelectPackages(t *testing.T) {
	t.Parallel()
	pkgs, err := packages([]byte(`{"ImportPath":"a","Doc":"uses {braces} and \"quotes\"}"}
{"ImportPath":"b","Deps":["a"]}`))
	if err != nil || len(pkgs) != 2 || pkgs[1].Deps[0] != "a" {
		t.Fatal(pkgs, err)
	}
	const app = mod + "internal/app"
	const engine = mod + "internal/engine"
	const session = mod + "internal/session"
	const db = mod + "internal/db"
	const api = mod + "internal/api"
	const server = mod + "internal/server"
	const oar = mod + "internal/dexoar"
	const native = mod + "apps/native"
	const view = native + "/internal/webview"
	const inapp = native + "/internal/inapp"
	pkgs = nil
	for _, name := range []string{api, app, engine, session, db, server, oar, native, view, inapp} {
		p := pkg{ImportPath: name, Dir: "/repo/" + strings.TrimPrefix(name, mod), TestGoFiles: []string{"a_test.go"}}
		switch name {
		case api:
			p.TestGoFiles = nil
		case app, inapp:
			p.Deps = []string{oar, engine, session}
		case engine, session:
			p.Deps = []string{oar}
		case db:
			p.TestGoFiles = nil
			p.XTestGoFiles = []string{"external_test.go"}
			p.XTestImports = []string{app}
		case server:
			p.Deps = []string{api}
		case native:
			p.Deps = []string{view}
		}
		pkgs = append(pkgs, p)
	}
	for _, tc := range []struct{ files, want []string }{
		{[]string{"docs/dev/releasing.md", "README.md"}, nil},
		{[]string{"packages/dexoar/src/index.ts"}, []string{inapp, db, oar}},
		{[]string{"apps/native/internal/webview/foo.go"}, []string{native, view}},
		{[]string{"internal/engine/foo.go"}, []string{inapp, db, engine}},
		{[]string{"api/openapi.yaml"}, []string{server}},
		{[]string{"go.mod"}, []string{native, inapp, view, db, oar, server}},
		{nil, []string{native, inapp, view, db, oar, engine, server, session}},
	} {
		if got := selectPackages(pkgs, tc.files, "/repo"); !slices.Equal(got, tc.want) {
			t.Errorf("%v: %v", tc.files, got)
		}
	}
}
func TestUserScopeBeforeSetup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	script, err := filepath.Abs("../go-affected-packages")
	if err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) string {
		cmd := exec.Command(name, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "MISE_PROJECT_ROOT="+root, "GITHUB_EVENT_NAME=push", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	run("git", "init", "-q")
	commit := func() {
		run("git", "add", ".")
		run("git", "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "change", "--allow-empty")
	}
	commit()
	check := func(base, want string) {
		if got := run(script, base, "HEAD", "--scope"); got != want {
			t.Errorf("%s: %q", base, got)
		}
	}
	const both = "go=true\nui=true\n"
	check("missing", both)
	check("HEAD", both)
	for _, file := range []string{"README.md", "VERSION", "docs/dev/web.md", "cmd/a", "internal/db/query.sql", "plugins/x/a.go", "go.mod", "go.sum", "apps/web/bun.lock", "apps/native/a.go", "apps/assets/a", ".mise/scripts/check-go", "unknown\nname"} {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0644); err != nil {
			t.Fatal(err)
		}
		commit()
		want := both
		switch file {
		case "README.md", "VERSION", "docs/dev/web.md":
			want = "go=false\nui=false\n"
		case "cmd/a", "internal/db/query.sql", "plugins/x/a.go":
			want = "go=true\nui=false\n"
		}
		check("HEAD~", want)
	}
	run("git", "mv", "apps/assets/a", "docs/moved.md")
	commit()
	check("HEAD~", both)
}
