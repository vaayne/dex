package app_test

import (
	"path/filepath"
	"strings"
	"testing"
	"uuid"
)

func TestUserManagesProjectsThroughCLI(t *testing.T) {
	t.Parallel()
	// Given a connected CLI with an Owner input.
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	dir := t.TempDir()
	release := holdCLIMCP(t, dir)
	id := newMachineCLISession(t, d, "", dir)
	turn := d.send(t, id, "Manage Dex")
	client := connectCLIMCP(t, awaitCLIMCP(t, dir))
	// When the Agent discovers the tools and retries a create.
	for _, name := range []string{"project_list", "project_get", "project_create", "project_update"} {
		if !strings.Contains(cliMCPText(t, callCLIMeta(t, client, "tool_search", map[string]any{"query": name, "limit": 1})), name+"(") {
			t.Fatalf("missing %s", name)
		}
	}
	key := uuid.NewV7().String()
	args := map[string]any{"requestId": key, "name": "Dex", "instructions": "keep"}
	for range 2 {
		requireCLIToolText(t, client, "project_create", args)
	}
	requireCLIToolError(t, client, "project_create", map[string]any{"name": "Changed", "requestId": key}, "already used")
	if got := requireCLIToolText(t, client, "project_get", map[string]any{"project": "dex"}); !strings.Contains(got, key) {
		t.Fatal(got)
	}
	// Then a second Project with the same name needs an ID.
	second := uuid.NewV7().String()
	args["requestId"] = second
	requireCLIToolText(t, client, "project_create", args)
	if got := requireCLIToolText(t, client, "project_list", map[string]any{}); strings.Count(got, `"id"`) != 2 || strings.Contains(got, "instructions") {
		t.Fatal(got)
	}
	if got := requireCLIToolText(t, client, "project_update", map[string]any{"project": "dex", "name": "wrong"}); !strings.Contains(got, "candidates") || !strings.Contains(got, key) || !strings.Contains(got, second) || strings.Contains(got, "instructions") {
		t.Fatal(got)
	}
	requireCLIToolText(t, client, "project_update", map[string]any{"project": key, "description": "new"})
	if got := requireCLIToolText(t, client, "project_get", map[string]any{"project": key}); !strings.Contains(got, "keep") || !strings.Contains(got, "new") || !strings.Contains(got, "Dex") {
		t.Fatal(got)
	}
	requireCLIToolError(t, client, "project_update", map[string]any{"project": key, "workdir": map[string]string{"runnerId": "", "path": dir}}, "Runner")
	requireCLIToolError(t, client, "project_update", map[string]any{"project": key, "workdir": map[string]string{"runnerId": "local", "path": filepath.Join(dir, "missing")}}, "invalid")
	finishCLIMCP(t, release, d, turn)
}

func TestUserDelegatesProjectReadsOnly(t *testing.T) {
	t.Parallel()
	// Given a Project and a parent that delegates tool calls.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Private"}, nil, 201)
	parent := newParent(t, d)
	// When delegated inputs try to create and change a Project.
	spawnChild(t, d, parent, "Create", `project_create {"name":"Unauthorized","requestId":"`+uuid.NewV7().String()+`"}`, "tool")
	spawnChild(t, d, parent, "Update", `project_update {"project":"Private","name":"Unauthorized"}`, "tool")
	db := taskResultDB(t, dir)
	for _, row := range waitResults(t, db, parent, 2) {
		got, _ := resultBody(t, row.content)["answer"].(string)
		if !strings.Contains(got, "bot tool not allowed here") {
			t.Fatalf("delegated write: %q", got)
		}
	}
	// Then the child can still read the unchanged list.
	spawnChild(t, d, parent, "Read", "project_list {}", "tool")
	for _, row := range waitResults(t, db, parent, 3) {
		got, _ := resultBody(t, row.content)["answer"].(string)
		if strings.Contains(got, "Private") && !strings.Contains(got, "Unauthorized") {
			return
		}
	}
	t.Fatal("missing unchanged project list")
}
