package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const body = `## What
Add a check.
## Why
Give feedback.
## How
Run the validator.
## Test
Run tests.
## Checklist
- [x] Check results.
- [X] Update docs.`

func TestUserPR(t *testing.T) {
	t.Parallel()
	base := pull{Title: "ci: " + strings.Repeat("🚀", 68), Body: body, Draft: false, Files: []any{"README.md"}}
	check := func(p pull, want string) {
		issues, err := validate(p)
		if err != nil || want == "" && len(issues) > 0 || !strings.Contains(strings.Join(issues, "\n"), want) {
			t.Errorf("%+v: %v %v, want %q", p, issues, err, want)
		}
	}
	check(base, "")
	for _, title := range []string{"CI: Add", "no scope", "ci: ", "ci: " + strings.Repeat("a", 69)} {
		p := base
		p.Title = title
		check(p, "Title")
	}
	for _, typ := range strings.Fields("feat fix chore refactor style perf build test revert") {
		p := base
		p.Title = typ + ": Add"
		check(p, "Conventional")
		if issues, err := commit(p.Title.(string)); err != nil || len(issues) == 0 {
			t.Fatal(typ, err)
		}
	}
	for _, name := range []string{"What", "Why", "How", "Test", "Checklist"} {
		p := base
		header := "## " + name
		p.Body = strings.Replace(body, header, "<!-- "+header+" -->", 1)
		check(p, header)
		_, rest, _ := strings.Cut(body, header)
		part, _, _ := strings.Cut(rest, "## ")
		p.Body = strings.Replace(body, header+part, header+"\n<!-- Example\ntext -->\n", 1)
		check(p, header)
	}
	for _, ref := range []string{"", "<!-- Optional -->", "Closes #530", "Refs #530"} {
		p := base
		p.Body = body + "\n## Refs\n" + ref
		check(p, "")
	}
	for _, files := range [][]any{{"a", "b", "c", "d", "e", "f"}, {"apps/web/README.md", "apps/native/README.md", "internal/app/app.go"}, {"api/openapi.yaml"}, {"internal/db/migrations/new.sql"}, {map[string]any{"path": "apps/web/src/components/card.test.tsx"}, "apps/web/src/routes/home.test.tsx"}} {
		p := base
		p.Files = files
		check(p, "")
	}
	ui := base
	ui.Files = []any{"apps/web/src/routes/home.tsx", "apps/web/src/components/card.tsx"}
	check(ui, "screenshots")
	for _, url := range []string{"https://github.com/user-attachments/assets/id", "https://github.com/vaayne/dex/assets/id"} {
		p := ui
		p.Body = body + "\n![View](" + url + ")"
		check(p, "")
		p.Body = body + "\n[View](" + url + ")"
		check(p, "screenshots")
	}
	reason := "Skipped `dev:screenshots` because the change renames a prop."
	ui.Body = body + "\n" + reason
	check(ui, "screenshots")
	ui.Draft = true
	for _, text := range []string{"Run `mise run dev:screenshots`.", "Skipped `dev:screenshots`.", "Not run: `mise run dev:screenshots`."} {
		ui.Body = strings.Replace(body, "Run tests.", text, 1)
		check(ui, "screenshots")
	}
	ui.Body = strings.Replace(body, "Run tests.", reason, 1)
	check(ui, "")
	for _, list := range []string{"- [ ] Check\n- [X] Update", "No items."} {
		p := base
		prefix, _, _ := strings.Cut(body, "- [x]")
		p.Body = prefix + list
		check(p, "checklist items")
		p.Draft = true
		check(p, "")
	}
	for _, p := range []pull{{}, {Title: "ci: test", Body: body, Draft: false, Files: []any{""}}} {
		if _, err := validate(p); err == nil {
			t.Error("accepted invalid metadata")
		}
	}
}
func TestUserCommit(t *testing.T) {
	t.Parallel()
	for _, message := range []string{"ci: 🚀 Add", "ci: " + strings.Repeat("a", 68), "Merge branch main", "Revert \"ci: Add\"", "fixup! ci: Add", "squash! ci: Add", "ci: Add\n\nDescribe Signed-off-by: as a term.\n\nRefs: #530\n"} {
		if issues, err := commit(message); err != nil || len(issues) > 0 {
			t.Fatal(issues, err)
		}
	}
	for _, message := range []string{"ci: ", "Bad subject", "ci: " + strings.Repeat("a", 69), "ci: Add\n\nExplain.\n\nSigned-off-by: V <v@example.test>\n"} {
		if issues, err := commit(message); err != nil || len(issues) == 0 {
			t.Fatal(message, err)
		}
	}
}

func TestUserChecksAllPages(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	data, err := json.Marshal(map[string]any{"isDraft": true, "body": body, "title": "ci: Add", "files": make([]string, 100)})
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase $1 in\n pr) printf %s '" + string(data) + "';;\n api) test \"$2\" = --paginate || exit 2; echo '[\"README.md\"]'; echo \"$PAGE\";;\n *) exit 2;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAGE", `["apps/web/src/components/new.tsx"]`)
	issues, err := check("pr", "123")
	if err != nil || len(issues) != 1 || !strings.Contains(issues[0], "screenshots") {
		t.Fatal(issues, err)
	}
	t.Setenv("PAGE", "["+strings.Repeat(`"a",`, 2998)+`"b"]`)
	if _, err := check("pr", "123"); err == nil || !strings.Contains(err.Error(), "3,000") {
		t.Fatal(err)
	}
}
