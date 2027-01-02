package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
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

func TestUserProjectMainUpdatesOwnProject(t *testing.T) {
	t.Parallel()
	// Given a connected CLI turn running in a Project Main on a direct Owner message.
	d := startDex(t, t.TempDir(), "")
	d.app.SetDexOARScript(writeTestDexOAR(t, dexoarFixtureScript))
	d.must(t, http.MethodPut, cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default"}}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", apiBot{Name: "Dex", Provider: cliProviderID, ModelID: "default"}, nil)
	var coder apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Coder", "provider": "faux", "modelId": "echo"}, &coder, http.StatusCreated)
	dir := t.TempDir()
	nextDir := t.TempDir()
	var own, other, twin1, twin2 bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]any{
		"name":         "Alpha",
		"icon":         "A",
		"description":  "initial desc",
		"instructions": "keep-instructions",
		"workdir":      bot.Workdir{RunnerID: "local", Path: dir},
	}, &own, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/projects", map[string]any{"name": "Beta", "description": "beta-desc", "instructions": "beta-inst"}, &other, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/projects", map[string]any{"name": "Twin", "description": "twin1"}, &twin1, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/projects", map[string]any{"name": "Twin", "description": "twin2"}, &twin2, http.StatusCreated)

	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: own.MainSessionID}
	release := holdCLIMCP(t, dir)
	released := false
	t.Cleanup(func() {
		if !released {
			_, _ = release.WriteString("release\n")
		}
	})
	receipt := c.send("Update Alpha")
	client := connectCLIMCP(t, awaitCLIMCP(t, dir))
	stream, disconnect := openTestSSE(t, d)
	if frame := readTestSSE(t, stream); frame != "event: ready\ndata: {}" {
		t.Fatalf("initial SSE frame = %q", frame)
	}

	// When Project Main updates its own Project by ID, Dex persists the change and broadcasts topics.
	requireCLIToolText(t, client, "project_update", map[string]any{
		"project":      own.ID,
		"description":  "updated-by-id",
		"instructions": "updated-inst",
	})
	seen := map[string]bool{}
	for !seen["projects"] || !seen["sessions"] || !seen["board"] {
		frame := readTestSSE(t, stream)
		payload, ok := strings.CutPrefix(frame, "event: invalidate\ndata: ")
		if !ok {
			t.Fatalf("unexpected SSE frame: %q", frame)
		}
		var event struct {
			Topics []string `json:"topics"`
		}
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatal(err)
		}
		for _, topic := range event.Topics {
			seen[topic] = true
		}
	}
	disconnect()

	var got bot.Project
	if err := json.Unmarshal([]byte(requireCLIToolText(t, client, "project_get", map[string]any{"project": own.ID})), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != own.ID || got.Name != "Alpha" || got.Icon != "A" || got.Description != "updated-by-id" || got.Instructions != "updated-inst" || got.Workdir == nil || got.Workdir.RunnerID != "local" || got.Workdir.Path != dir {
		t.Fatalf("project_get after ID update = %+v", got)
	}
	var list struct {
		Projects []bot.Project `json:"projects"`
	}
	d.must(t, http.MethodGet, "/api/projects", nil, &list)
	foundOwn := false
	for _, p := range list.Projects {
		if p.ID == own.ID {
			foundOwn = true
			if p.Description != "updated-by-id" || p.Instructions != "updated-inst" || p.Name != "Alpha" || p.Icon != "A" || p.Workdir == nil || p.Workdir.Path != dir {
				t.Fatalf("GET /api/projects entry = %+v", p)
			}
		}
	}
	if !foundOwn {
		t.Fatalf("own project %s missing from GET /api/projects", own.ID)
	}

	// Updating by case-insensitive unique name keeps omitted fields intact.
	requireCLIToolText(t, client, "project_update", map[string]any{"project": "aLpHa", "description": "updated-by-name"})
	if err := json.Unmarshal([]byte(requireCLIToolText(t, client, "project_get", map[string]any{"project": own.ID})), &got); err != nil {
		t.Fatal(err)
	}
	if got.Description != "updated-by-name" || got.Instructions != "updated-inst" || got.Name != "Alpha" || got.Icon != "A" {
		t.Fatalf("project_get after name update = %+v", got)
	}

	// Invalid workdir checks still fail.
	requireCLIToolError(t, client, "project_update", map[string]any{"project": own.ID, "workdir": map[string]string{"runnerId": "", "path": dir}}, "Runner")
	requireCLIToolError(t, client, "project_update", map[string]any{"project": own.ID, "workdir": map[string]string{"runnerId": "local", "path": filepath.Join(dir, "missing")}}, "invalid")

	// Valid workdir update and clear succeed during the active pending turn; Main stays pinned and new Sessions inherit.
	requireCLIToolText(t, client, "project_update", map[string]any{"project": own.ID, "workdir": map[string]string{"runnerId": "local", "path": nextDir}})
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &got)
	if got.Workdir == nil || got.Workdir.RunnerID != "local" || got.Workdir.Path != nextDir {
		t.Fatalf("project workdir after update = %+v", got.Workdir)
	}
	var mainView api.Session
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/coordinator/sessions/%d", own.MainSessionID), nil, &mainView)
	if mainView.RunnerId == nil || *mainView.RunnerId != "local" || mainView.Cwd != dir {
		t.Fatalf("active Main location changed: %+v", mainView)
	}
	if pwd := requireCLIDirectText(t, client, "runner_bash", map[string]any{"command": "pwd"}); !strings.Contains(pwd, dir) {
		t.Fatalf("active CLI pwd = %q, want %q", pwd, dir)
	}
	var fresh1 api.Session
	d.must(t, http.MethodPost, "/api/bots/coordinator/sessions", map[string]string{"projectId": own.ID}, &fresh1, http.StatusCreated)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", fresh1.Id), map[string]string{"provider": "faux", "modelId": "bash", "thinkingLevel": "off"}, nil)
	if pwd := taskTurnForBot(t, d, "coordinator", fresh1.Id, "pwd"); pwd != "bash: "+nextDir {
		t.Fatalf("new session after workdir update pwd = %q, want %q", pwd, "bash: "+nextDir)
	}
	requireCLIToolText(t, client, "project_update", map[string]any{"project": own.ID, "workdir": map[string]string{"runnerId": "", "path": ""}})
	var cleared bot.Project
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &cleared)
	if cleared.Workdir != nil {
		t.Fatalf("project workdir after clear = %+v, want nil", cleared.Workdir)
	}
	var fresh2 api.Session
	d.must(t, http.MethodPost, "/api/bots/coordinator/sessions", map[string]string{"projectId": own.ID}, &fresh2, http.StatusCreated)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", fresh2.Id), map[string]string{"provider": "faux", "modelId": "bash", "thinkingLevel": "off"}, nil)
	defaultWorkspace := filepath.Join(d.dataDir(t), "agents", "coordinator", "workspace")
	if pwd := taskTurnForBot(t, d, "coordinator", fresh2.Id, "pwd"); pwd != "bash: "+defaultWorkspace {
		t.Fatalf("new session after workdir clear pwd = %q, want %q", pwd, "bash: "+defaultWorkspace)
	}
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/coordinator/sessions/%d", own.MainSessionID), nil, &mainView)
	if mainView.Cwd != dir {
		t.Fatalf("active Main cwd after clear = %q, want %q", mainView.Cwd, dir)
	}

	// Duplicate name protection returns candidates without writing; retry by ID allows only own Project.
	var dup bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]any{"name": "Alpha", "description": "dup-desc"}, &dup, http.StatusCreated)
	ambiguous := requireCLIToolText(t, client, "project_update", map[string]any{"project": "alpha", "description": "ambiguous"})
	if !strings.Contains(ambiguous, "candidates") || !strings.Contains(ambiguous, own.ID) || !strings.Contains(ambiguous, dup.ID) || strings.Contains(ambiguous, "instructions") {
		t.Fatalf("ambiguous duplicate response = %q", ambiguous)
	}
	var ownAfter, dupAfter bot.Project
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &ownAfter)
	d.must(t, http.MethodGet, "/api/projects/"+dup.ID, nil, &dupAfter)
	if ownAfter.Description != "updated-by-name" || dupAfter.Description != "dup-desc" {
		t.Fatalf("duplicate name wrote unexpectedly: own=%+v dup=%+v", ownAfter, dupAfter)
	}
	requireCLIToolText(t, client, "project_update", map[string]any{"project": own.ID, "description": "resolved-own"})
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &ownAfter)
	d.must(t, http.MethodGet, "/api/projects/"+dup.ID, nil, &dupAfter)
	if ownAfter.Description != "resolved-own" || dupAfter.Description != "dup-desc" {
		t.Fatalf("ID retry affected wrong project: own=%+v dup=%+v", ownAfter, dupAfter)
	}
	requireCLIToolError(t, client, "project_update", map[string]any{"project": dup.ID, "description": "forbidden-dup"}, "bot tool not allowed here")
	d.must(t, http.MethodGet, "/api/projects/"+dup.ID, nil, &dupAfter)
	if dupAfter.Description != "dup-desc" {
		t.Fatalf("duplicate sibling mutated: %+v", dupAfter)
	}

	// Cross-project updates are rejected, including duplicate names matching only other Projects.
	for _, ref := range []string{"Beta", other.ID, "Twin"} {
		requireCLIToolError(t, client, "project_update", map[string]any{"project": ref, "description": "hacked"}, "bot tool not allowed here")
	}
	for id, wantDesc := range map[string]string{other.ID: "beta-desc", twin1.ID: "twin1", twin2.ID: "twin2"} {
		var check bot.Project
		d.must(t, http.MethodGet, "/api/projects/"+id, nil, &check)
		if check.Description != wantDesc {
			t.Fatalf("other project %s mutated: got %q, want %q", id, check.Description, wantDesc)
		}
	}

	// No other write tools are unlocked for Project Main.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"project_create", map[string]any{"name": "New", "requestId": uuid.NewV7().String()}},
		{"bot_create", map[string]any{"name": "NewBot"}},
		{"bot_update", map[string]any{"bot": "coordinator", "name": "Hacked"}},
		{"bot_update", map[string]any{"bot": coder.ID, "name": "Hacked"}},
		{"bot_delete", map[string]any{"bot": coder.ID, "reason": "test"}},
		{"provider_create", map[string]any{"id": "new-prov", "api": "oar", "args": "demo"}},
		{"provider_update", map[string]any{"id": cliProviderID, "name": "Hacked"}},
	} {
		requireCLIToolError(t, client, tc.name, tc.args, "bot tool not allowed here")
	}

	released = true
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	conn := sessionDB(t, d)
	eventually(t, "settled CLI", func() (bool, any) { status, _, _ := receiptState(t, conn, receipt); return status == "done", status })
}

func TestUserProjectMainNativeAndBoundaryUpdates(t *testing.T) {
	t.Parallel()
	// Given a Dex server with faux/tool default and a registered CLI provider for non-Owner Project Main turns.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	d.app.SetDexOARScript(writeTestDexOAR(t, dexoarFixtureScript))
	d.must(t, http.MethodPut, cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default"}}, nil)
	conn := sessionDB(t, d)

	var own, other bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]any{
		"name":         "Alpha",
		"icon":         "A",
		"description":  "init",
		"instructions": "keep",
	}, &own, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/projects", map[string]any{
		"name":        "Beta",
		"description": "beta-init",
	}, &other, http.StatusCreated)

	// Native Project Main direct Owner updates own Project by name and ID, and rejects broader writes.
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", own.MainSessionID), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
	if got := taskTurnForBot(t, d, "coordinator", own.MainSessionID, "project_update "+taskJSON(t, map[string]any{"project": "alpha", "description": "native-by-name"})); !strings.HasPrefix(got, "tool: ") {
		t.Fatalf("native update by name: %s", got)
	}
	var saved bot.Project
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &saved)
	if saved.Description != "native-by-name" || saved.Instructions != "keep" || saved.Icon != "A" || saved.Name != "Alpha" {
		t.Fatalf("after native name update: %+v", saved)
	}
	if got := taskTurnForBot(t, d, "coordinator", own.MainSessionID, "project_update "+taskJSON(t, map[string]any{"project": own.ID, "description": "native-by-id"})); !strings.HasPrefix(got, "tool: ") {
		t.Fatalf("native update by ID: %s", got)
	}
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &saved)
	if saved.Description != "native-by-id" || saved.Instructions != "keep" {
		t.Fatalf("after native ID update: %+v", saved)
	}
	for _, cmd := range []string{
		"project_update " + taskJSON(t, map[string]any{"project": "Beta", "description": "hacked"}),
		"project_update " + taskJSON(t, map[string]any{"project": other.ID, "description": "hacked"}),
		"project_create " + taskJSON(t, map[string]any{"name": "Blocked", "requestId": uuid.NewV7().String()}),
		"bot_update " + taskJSON(t, map[string]any{"bot": "coordinator", "name": "Hacked"}),
	} {
		if got := taskTurnForBot(t, d, "coordinator", own.MainSessionID, cmd); !strings.Contains(got, "bot tool not allowed here") {
			t.Fatalf("%s: %s", cmd, got)
		}
	}
	var otherSaved bot.Project
	d.must(t, http.MethodGet, "/api/projects/"+other.ID, nil, &otherSaved)
	if otherSaved.Description != "beta-init" {
		t.Fatalf("other mutated: %+v", otherSaved)
	}
	if count(t, conn, "SELECT count(*) FROM projects") != 2 {
		t.Fatal("project_create changed project count")
	}

	// Project non-Main sessions (Child, standalone, Task delivery) fail even on direct Web Owner input.
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", own.MainSessionID), map[string]string{"provider": "faux", "modelId": "spawn", "thinkingLevel": "off"}, nil)
	childAnswer := taskTurnForBot(t, d, "coordinator", own.MainSessionID, childJSON(t, map[string]any{
		"bot":       "coordinator",
		"projectId": own.ID,
		"title":     "Child",
		"message":   "project_update " + taskJSON(t, map[string]any{"project": own.ID, "description": "from-child"}),
		"provider":  "faux",
		"modelId":   "tool",
	}))
	var child childRef
	toolJSON(t, childAnswer, &child)
	childResults := waitResults(t, conn, own.MainSessionID, 1)
	if got, _ := resultBody(t, childResults[0].content)["answer"].(string); !strings.Contains(got, "bot tool not allowed here") {
		t.Fatalf("delegated project child: %q", got)
	}
	if got := taskTurnForBot(t, d, "coordinator", child.conversation(t), "project_update "+taskJSON(t, map[string]any{"project": own.ID, "description": "child-web"})); !strings.Contains(got, "bot tool not allowed here") {
		t.Fatalf("direct Owner in project child: %s", got)
	}

	var standalone api.Session
	d.must(t, http.MethodPost, "/api/bots/coordinator/sessions", map[string]string{"projectId": own.ID}, &standalone, http.StatusCreated)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", standalone.Id), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
	if got := taskTurnForBot(t, d, "coordinator", standalone.Id, "project_update "+taskJSON(t, map[string]any{"project": own.ID, "description": "standalone-web"})); !strings.Contains(got, "bot tool not allowed here") {
		t.Fatalf("direct Owner in project standalone session: %s", got)
	}

	var deliveryWork api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"projectId": own.ID, "assigneeBotId": "default", "title": "Delivery", "status": "in_progress"}, &deliveryWork, http.StatusCreated)
	waitQuiet(t, conn)
	if got := taskTurnForBot(t, d, "default", *deliveryWork.ResponsibleSessionId, "project_update "+taskJSON(t, map[string]any{"project": own.ID, "description": "delivery-web"})); !strings.Contains(got, "bot tool not allowed here") {
		t.Fatalf("direct Owner in project task delivery: %s", got)
	}
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &saved)
	if saved.Description != "native-by-id" {
		t.Fatalf("non-Main sessions mutated own project: %+v", saved)
	}

	// Real non-Owner Project Main turns (child result and task review wake) fail via Connected CLI MCP.
	holdTurn := func(dir string) func() {
		release := holdCLIMCP(t, dir)
		released := false
		t.Cleanup(func() {
			if !released {
				_, _ = release.WriteString("release\n")
			}
		})
		return func() {
			if !released {
				released = true
				if _, err := release.WriteString("release\n"); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	childDir, gateDir := t.TempDir(), t.TempDir()
	var childProj bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]any{
		"name":        "ChildTurn",
		"description": "child-init",
		"workdir":     bot.Workdir{RunnerID: "local", Path: childDir},
	}, &childProj, http.StatusCreated)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", childProj.MainSessionID), map[string]string{"provider": "faux", "modelId": "spawn", "thinkingLevel": "off"}, nil)
	taskTurnForBot(t, d, "coordinator", childProj.MainSessionID, childJSON(t, map[string]any{
		"bot":       "coordinator",
		"projectId": childProj.ID,
		"title":     "GateChild",
		"message":   taskGate(t, gateDir, "child-nonowner"),
		"provider":  "faux",
		"modelId":   "bash",
	}))
	waitTaskFile(t, filepath.Join(gateDir, "child-nonowner.pid"))
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", childProj.MainSessionID), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	releaseChildTurn := holdTurn(childDir)
	releaseResultGate(t, gateDir, "child-nonowner")
	childClient := connectCLIMCP(t, awaitCLIMCP(t, childDir))
	var childSubID, childSubSource string
	if err := conn.QueryRowContext(t.Context(), `SELECT id, source FROM submissions WHERE session_id = ? AND status = 'pending' ORDER BY rowid DESC LIMIT 1`, childProj.MainSessionID).Scan(&childSubID, &childSubSource); err != nil || childSubSource != "child" {
		t.Fatalf("pending child submission id=%q source=%q err=%v", childSubID, childSubSource, err)
	}
	requireCLIToolError(t, childClient, "project_update", map[string]any{"project": childProj.ID, "description": "from-child-turn"}, "bot tool not allowed here")
	releaseChildTurn()
	waitSettled(t, conn, childSubID)
	d.must(t, http.MethodGet, "/api/projects/"+childProj.ID, nil, &saved)
	if saved.Description != "child-init" {
		t.Fatalf("child result turn mutated project: %+v", saved)
	}

	reviewDir := t.TempDir()
	var reviewProj bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]any{
		"name":        "ReviewTurn",
		"description": "review-init",
		"workdir":     bot.Workdir{RunnerID: "local", Path: reviewDir},
	}, &reviewProj, http.StatusCreated)
	// Start the Task while default uses echo so delivery settles without a failure wake on Project Main.
	d.setModel(t, "echo")
	var reviewWork api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"projectId": reviewProj.ID, "assigneeBotId": "default", "title": "Review", "status": "in_progress"}, &reviewWork, http.StatusCreated)
	waitQuiet(t, conn)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", reviewProj.MainSessionID), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	releaseReviewTurn := holdTurn(reviewDir)
	taskTool(t, d, *reviewWork.ResponsibleSessionId, "task_update", map[string]string{"id": reviewWork.Key, "status": "in_review", "result": "Ready"})
	reviewClient := connectCLIMCP(t, awaitCLIMCP(t, reviewDir))
	var reviewSubID, reviewSubSource string
	if err := conn.QueryRowContext(t.Context(), `SELECT id, source FROM submissions WHERE session_id = ? AND status = 'pending' ORDER BY rowid DESC LIMIT 1`, reviewProj.MainSessionID).Scan(&reviewSubID, &reviewSubSource); err != nil || reviewSubSource != "wake" {
		t.Fatalf("pending review submission id=%q source=%q err=%v", reviewSubID, reviewSubSource, err)
	}
	requireCLIToolError(t, reviewClient, "project_update", map[string]any{"project": reviewProj.ID, "description": "from-wake-turn"}, "bot tool not allowed here")
	releaseReviewTurn()
	waitSettled(t, conn, reviewSubID)
	d.must(t, http.MethodGet, "/api/projects/"+reviewProj.ID, nil, &saved)
	if saved.Description != "review-init" {
		t.Fatalf("review wake turn mutated project: %+v", saved)
	}

	// Bot Main forwarding via session_send to Coordinator non-Project Main (source='parent') is rejected.
	var coordMain sessionListItem
	d.must(t, http.MethodGet, "/api/bots/coordinator/sessions/main", nil, &coordMain)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", coordMain.ID), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
	defaultMain := d.mainSession(t)
	callSessionTool(t, d, defaultMain, "session_send", map[string]any{
		"id":      strconv.FormatInt(coordMain.ID, 10),
		"message": "project_update " + taskJSON(t, map[string]any{"project": own.ID, "description": "from-parent"}),
	})
	var parentSubStatus, parentSubAnswer string
	eventually(t, "forwarded coordinator turn settled", func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT status, coalesce(answer, '') FROM submissions WHERE session_id = ? AND source = 'parent' AND session_sender_id = ? ORDER BY rowid DESC LIMIT 1`, coordMain.ID, defaultMain).Scan(&parentSubStatus, &parentSubAnswer)
		return err == nil && parentSubStatus == "done", fmt.Sprintf("status=%q answer=%q err=%v", parentSubStatus, parentSubAnswer, err)
	})
	if !strings.Contains(parentSubAnswer, "bot tool not allowed here") {
		t.Fatalf("forwarded session_send answer = %q", parentSubAnswer)
	}
	d.must(t, http.MethodGet, "/api/projects/"+own.ID, nil, &saved)
	if saved.Description != "native-by-id" {
		t.Fatalf("forwarded session_send mutated own project: %+v", saved)
	}
}
