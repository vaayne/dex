package app_test

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/prompts"
	"github.com/vaayne/dex/internal/runner/runnertest"
	"github.com/vaayne/dex/internal/task"
)

func TestUserCreatesProjects(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	const path = "/api/projects"
	var list struct {
		Projects []bot.Project `json:"projects"`
	}
	d.must(t, "GET", path, nil, &list)
	if len(list.Projects) != 0 {
		t.Fatal(list)
	}
	d.must(t, "POST", path, map[string]string{"name": "  "}, nil, 400)
	d.setModel(t, "echo")
	var custom apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Coordinator"}, &custom, 201)
	var first, second, retry bot.Project
	body := map[string]string{"name": "Coordinator", "requestId": uuid.NewV7().String()}
	var wg sync.WaitGroup
	var results [4]bot.Project
	for i := range results {
		wg.Go(func() { d.must(t, "POST", path, body, &results[i], 201) })
	}
	wg.Wait()
	first = results[0]
	for _, r := range results {
		if r != first {
			t.Fatal(results)
		}
	}
	d.setModel(t, "shout")
	d.must(t, "POST", path, body, &retry, 201)
	d.must(t, "POST", path, map[string]string{"name": "Coordinator"}, &second, 201)
	if first != retry || first.ID == "" || first.MainSessionID <= 0 || second.ID == first.ID || second.MainSessionID <= first.MainSessionID {
		t.Fatal(first, retry, second)
	}
	body["name"] = "changed"
	d.must(t, "POST", path, body, nil, 409)
	d.must(t, "PATCH", path+"/"+first.ID, map[string]string{"name": "renamed"}, nil)
	d.must(t, "GET", path+"/"+first.ID, nil, &retry)
	if retry.Name != "renamed" || retry.MainSessionID != first.MainSessionID {
		t.Fatal(retry)
	}

	body["name"] = "Coordinator"
	d.must(t, "POST", path, body, &retry, 201)
	if retry.Name != "renamed" || retry.MainSessionID != first.MainSessionID {
		t.Fatal(retry)
	}
	d.must(t, "GET", path, nil, &list)
	if len(list.Projects) != 2 {
		t.Fatal(list)
	}
	var c apiBot
	d.must(t, "GET", "/api/bots/coordinator", nil, &c)
	if c.ModelID != "echo" || c.ID == custom.ID || c.ThinkingLevel != "off" {
		t.Fatal(c)
	}
	var main sessionListItem
	d.must(t, "GET", "/api/bots/coordinator/sessions/main", nil, &main)
	if main.ID == first.MainSessionID || main.ID == second.MainSessionID {
		t.Fatal(main)
	}
	ctx := t.Context()
	q := sqlc.New(taskResultDB(t, d.dataDir(t)))
	for id, want := range map[int64]task.Role{first.MainSessionID: task.RoleNone, main.ID: task.RoleManager} {
		conv, err := q.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		actor, err := task.BotForInput(ctx, q, conv, sqlc.Submission{ID: "input"})
		if err != nil {
			t.Fatal(err)
		}
		got, err := task.CanAct(ctx, q, actor, db.SourceUser, sqlc.Task{AssigneeBotID: "coordinator"})
		if err != nil || got != want {
			t.Fatal(id, got, err)
		}
	}
	for _, id := range []int64{second.MainSessionID, main.ID} {
		d.must(t, "PATCH", path+"/"+first.ID, map[string]int64{"mainSessionId": id}, nil, 400)
	}
	chat := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: first.MainSessionID}
	chat.send("project input")
	chat.watch().until(t, "project answer", answered("echo: project input"))
}

func TestUserRetriesProjectAfterRollback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := controlWriteDB(t, dir)
	ctx := t.Context()
	exec := func(stmt string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE session_id_watermark SET last_id=500;
 CREATE TRIGGER fail_project BEFORE INSERT ON projects BEGIN SELECT RAISE(ABORT,'rollback'); END;`)
	body := map[string]string{"name": "test", "requestId": uuid.NewV7().String()}
	d.must(t, "POST", "/api/projects", body, nil, 500)
	var clean bool
	if err := conn.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM bots WHERE id='coordinator') AND NOT EXISTS(SELECT 1 FROM sessions WHERE project_id IS NOT NULL) AND (SELECT last_id FROM session_id_watermark)=500`).Scan(&clean); err != nil || !clean {
		t.Fatal(clean, err)
	}
	exec("DROP TRIGGER fail_project")
	var p bot.Project
	d.must(t, "POST", "/api/projects", body, &p, 201)
	if p.MainSessionID != 501 {
		t.Fatal(p)
	}
	d.stop()
	d = startDex(t, dir, "")
	var reopened bot.Project
	d.must(t, "GET", "/api/projects/"+p.ID, nil, &reopened)
	if reopened != p {
		t.Fatal(reopened)
	}
	exec(`INSERT INTO task_numbers(number) VALUES(1);
 INSERT INTO tasks(id,assignee_bot_id,title,status,number,created_at,updated_at,project_id) SELECT 'task','coordinator','work','ready',1,1,1,id FROM projects;
 INSERT INTO task_sessions(task_id,session_id,linked_at) VALUES('task',501,1)`)
	d.must(t, "GET", "/api/projects/"+p.ID, nil, nil, 409)
}

func TestUserKeepsBotOnCoordinatorIDCollision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := controlWriteDB(t, dir)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('coordinator','Existing','faux','echo',1)`); err != nil {
		t.Fatal(err)
	}
	d.must(t, "POST", "/api/projects", map[string]string{"name": "test"}, nil, 409)
	var existing apiBot
	d.must(t, "GET", "/api/bots/coordinator", nil, &existing)
	if existing.Name != "Existing" {
		t.Fatal(existing)
	}
	existing.Name = "Legacy"
	d.must(t, "PUT", "/api/bots/coordinator", existing, &existing)
	if existing.Name != "Legacy" || existing.ModelID != "echo" {
		t.Fatal(existing)
	}
	d.mainSession(t)
}

func TestUserCreatesProjectWithWorkdir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, t.TempDir(), "")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "test", "icon": "A", "description": "desc", "instructions": "instructions", "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
	if p.Workdir == nil || p.Workdir.RunnerID != "local" || p.Workdir.Path != dir || p.Icon != "A" || p.Description != "desc" || p.Instructions != "instructions" {
		t.Fatal(p)
	}
	var renamed bot.Project
	d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]string{"name": "renamed"}, &renamed)
	if renamed.Workdir == nil || *renamed.Workdir != *p.Workdir || renamed.Name != "renamed" {
		t.Fatal(renamed)
	}
	var edited bot.Project
	d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]any{"workdir": bot.Workdir{}}, &edited)
	if edited.Workdir != nil || edited.Name != "renamed" || edited.MainSessionID != p.MainSessionID {
		t.Fatal(edited)
	}
}

func TestUserCannotSendProjectInputToDirectChat(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	main := d.mainSession(t)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "work"}, &p, 201)
	base := fmt.Sprintf("/api/bots/default/sessions/%d", main)
	conn := taskResultDB(t, dir)
	for _, ref := range []string{p.ID, "", uuid.NewV7().String()} {
		id := uuid.NewV7().String()
		status, _ := d.call(t, "POST", base+"/messages", map[string]string{"id": id, "text": "wrong context", "projectId": ref})
		var submitted bool
		if err := conn.QueryRowContext(t.Context(), "SELECT EXISTS(SELECT 1 FROM submissions WHERE id=?)", id).Scan(&submitted); err != nil || status != 400 || submitted {
			t.Fatalf("projectId %q: status=%d submitted=%t err=%v", ref, status, submitted, err)
		}
	}
	for _, action := range []string{"continue", "compact", "clear", "fork"} {
		body := map[string]any{"id": uuid.NewV7().String(), "projectId": p.ID}
		if action == "fork" {
			body["entryId"] = 1
		}
		d.must(t, "POST", base+"/"+action, body, nil, 400)
	}
	w := d.watch(t, main)
	d.send(t, main, "direct")
	w.until(t, "direct reply", answered("echo: direct"))
}

func TestUserSelectsProjectRunnerExplicitly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := controlWriteDB(t, dir)
	ctx := t.Context()
	if _, err := conn.ExecContext(ctx, `INSERT INTO runners(id,name,kind,config,secret,created_at,updated_at,description) VALUES('machine-1','My machine','ssh','{}','',1,1,''),('bad','Other','other','{}','',1,1,'')`); err != nil {
		t.Fatal(err)
	}
	invalid := []map[string]string{
		{"path": dir}, {"runnerId": "", "path": dir}, {"runnerId": "local"}, {"runnerId": "local", "path": "relative"},
		{"runnerId": "local", "path": dir + "/missing"}, {"runnerId": "LOCAL", "path": ""}, {"runnerId": "My machine", "path": ""}, {"runnerId": "missing", "path": ""}, {"runnerId": "bad", "path": ""},
	}
	for _, w := range invalid {
		d.must(t, "POST", "/api/projects", map[string]any{"name": "bad", "workdir": w}, nil, 400)
	}
	var clean bool
	if err := conn.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM bots WHERE id='coordinator') AND NOT EXISTS(SELECT 1 FROM sessions WHERE project_id IS NOT NULL) AND NOT EXISTS(SELECT 1 FROM projects)`).Scan(&clean); err != nil || !clean {
		t.Fatal(clean, err)
	}
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "work", "workdir": bot.Workdir{RunnerID: "local"}}, &p, 201)
	if p.Workdir == nil || p.Workdir.RunnerID != "local" || p.Workdir.Path != "" {
		t.Fatal(p)
	}
	path := "/api/projects/" + p.ID
	for _, w := range invalid {
		d.must(t, "PATCH", path, map[string]any{"name": "bad", "workdir": w}, nil, 400)
	}
	var saved bot.Project
	d.must(t, "GET", path, nil, &saved)
	if saved.Name != "work" || saved.Workdir == nil || *saved.Workdir != *p.Workdir {
		t.Fatal(saved)
	}
	for _, id := range []string{"machine-1", "local", ""} {
		d.must(t, "PATCH", path, map[string]any{"workdir": bot.Workdir{RunnerID: id}}, nil)
		var got bot.Project
		d.must(t, "GET", path, nil, &got)
		if id == "" {
			if got.Workdir != nil {
				t.Fatal(got)
			}
		} else if got.Workdir == nil || got.Workdir.RunnerID != id || got.Workdir.Path != "" {
			t.Fatal(got)
		}
	}
}

func TestUserChecksLocalProjectPathBeforeCreatingCoordinator(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	home := filepath.Join(dir, "agents", "coordinator")
	workspace := filepath.Join(home, "workspace")
	create := func(path string, want int) {
		t.Helper()
		d.must(t, "POST", "/api/projects", map[string]any{"name": "work", "workdir": bot.Workdir{RunnerID: "local", Path: path}}, nil, want)
	}
	// An explicit directory must exist before validation, even for the Bot workspace.
	for _, path := range []string{filepath.Join(dir, "missing"), workspace} {
		create(path, 400)
		if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("project validation created Coordinator home: %v", err)
		}
	}
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(workspace, "existing")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	create(existing, 400)
	create(workspace, 201)
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}

func TestUserSwitchesProjectContext(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	d := startDex(t, data, "")
	d.setModel(t, "section")
	b := &bots{t: t, d: d}
	var chats []botSession
	conn := taskResultDB(t, data)
	for _, name := range []string{"Alpha", "Beta"} {
		dir := t.TempDir()
		var p bot.Project
		d.must(t, "POST", "/api/projects", map[string]any{"name": name, "instructions": "instructions-" + name, "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
		c := botSession{bots: b, bot: "coordinator", id: p.MainSessionID}
		chats = append(chats, c)
		memory := filepath.Join(data, "memory", "agents", "project-"+p.ID)
		if err := os.MkdirAll(memory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(memory, "MEMORY.md"), []byte("memory-"+name), 0600); err != nil {
			t.Fatal(err)
		}
		c.send("instructions")
		c.watch().until(t, "project instructions", answeredWith("instructions-"+name))
		c.send("agent-memory")
		c.watch().until(t, "project memory", answeredWith("memory-"+name))
		d.must(t, "PUT", fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", c.id), map[string]string{"provider": "faux", "modelId": "bash", "thinkingLevel": "off"}, nil)
		receipt := c.send("pwd")
		c.watch().until(t, "working directory", answered("bash: "+dir))
		eventually(t, "settled project input", func() (bool, any) { status, _, _ := receiptState(t, conn, receipt); return status == "done", status })
		next := t.TempDir()
		d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]any{"workdir": bot.Workdir{RunnerID: "local", Path: next}}, nil)
		if got := taskTurnForBot(t, d, "coordinator", c.id, "pwd"); got != "bash: "+dir {
			t.Fatal(got)
		}
		var fresh api.Session
		d.must(t, "POST", "/api/bots/coordinator/sessions", map[string]string{"projectId": p.ID}, &fresh, 201)
		d.must(t, "PUT", fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", fresh.Id), map[string]string{"provider": "faux", "modelId": "bash", "thinkingLevel": "off"}, nil)
		if got := taskTurnForBot(t, d, "coordinator", fresh.Id, "pwd"); got != "bash: "+next {
			t.Fatal(got)
		}
	}
	d.setModel(t, "bash")
	if got := taskTurn(t, d, d.mainSession(t), "pwd"); got != "bash: "+filepath.Join(data, "agents", "default", "workspace") {
		t.Fatal(got)
	}
	var main sessionListItem
	d.must(t, "GET", "/api/bots/coordinator/sessions/main", nil, &main)
	ordinary := botSession{bots: b, bot: "coordinator", id: main.ID}
	message := ordinary.send("instructions")
	eventually(t, "settled ordinary input", func() (bool, any) { status, _, _ := receiptState(t, conn, message); return status == "done", status })
	records, err := sqlc.New(conn).ListDreamInput(t.Context(), sqlc.ListDreamInputParams{BotID: "coordinator", AfterSettledAt: sql.NullInt64{Valid: true}, MaxRows: 100})
	if err != nil || len(records) != 1 || records[0].ID != message {
		t.Fatalf("Dream input = %v, %v, want only %s", records, err, message)
	}
	chats[0].send("echo alpha")
	chats[0].watch().until(t, "return to Alpha", answered("bash: alpha"))
}

func TestUserRunsProjectMainOnCLI(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.app.SetDexOARScript(writeTestDexOAR(t, dexoarFixtureScript))
	d.must(t, "PUT", cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default"}}, nil)
	d.must(t, "PUT", "/api/bots/default", apiBot{Name: "Dex", Provider: cliProviderID, ModelID: "default"}, nil)
	dir := t.TempDir()
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "CLI", "instructions": "cli-project-marker", "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	root := filepath.Join(d.dataDir(t), "memory")
	writeFile(t, filepath.Join(root, "MEMORY.md"), "private-global")
	writeFile(t, filepath.Join(root, "agents", "coordinator", "MEMORY.md"), "private-bot")
	writeFile(t, filepath.Join(root, "agents", ".project-shared", "global.md"), "concise replies")
	writeFile(t, filepath.Join(root, "agents", ".project-shared", "bot-coordinator.md"), "confirm assumptions")
	writeFile(t, filepath.Join(root, "agents", "project-"+p.ID, "MEMORY.md"), "project note")
	release := holdCLIMCP(t, dir)
	receipt := c.send("project CLI")
	client := connectCLIMCP(t, awaitCLIMCP(t, dir))
	prompt := cliSystemPrompt(t, dir)
	if got := requireCLIDirectText(t, client, "runner_bash", map[string]any{"command": "pwd"}); !strings.Contains(got, dir) {
		t.Fatalf("CLI pwd = %q", got)
	}
	logCLISetup(t, client, prompt, map[string]int{})
	assertProjectMainGuidance(t, prompt)
	if strings.Contains(prompt, "private-") || !strings.Contains(prompt, "concise replies") || !strings.Contains(prompt, "confirm assumptions") || !strings.Contains(prompt, "project note") {
		t.Fatal("incorrect CLI Project memory")
	}
	if got := requireCLIToolText(t, client, "memory_search", map[string]any{"query": "concise"}); got != "No matches found." {
		t.Fatal(got)
	}
	if got := requireCLIToolText(t, client, "memory_search", map[string]any{"query": "concise", "scope": "global_summary"}); !strings.Contains(got, "concise replies") {
		t.Fatal(got)
	}
	requireCLIToolText(t, client, "memory_write", map[string]any{"scope": "project", "path": "note.md", "content": "project only"})
	if got := requireCLIToolText(t, client, "memory_read", map[string]any{"path": "note.md"}); got != "project only" {
		t.Fatal(got)
	}
	for _, scope := range []string{"global", "bot", "bot_summary", "global_summary"} {
		if !callCLITool(t, client, "memory_write", map[string]any{"scope": scope, "path": "SUMMARY.md", "content": "blocked"}).IsError {
			t.Fatal(scope)
		}
	}
	if !callCLITool(t, client, "memory_read", map[string]any{"scope": "global_summary", "path": "MEMORY.md"}).IsError {
		t.Fatal("CLI read Global index")
	}
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	conn := sessionDB(t, d)
	eventually(t, "settled CLI", func() (bool, any) { status, _, _ := receiptState(t, conn, receipt); return status == "done", status })
	if got := waitTaskFile(t, filepath.Join(dir, "cli-system")); !strings.Contains(got, "cli-project-marker") {
		t.Fatal("missing project instructions")
	}
}

func TestUserKeepsProjectNoticesAndUnreadResultsSeparate(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	conn := sessionDB(t, d)
	var sessions []botSession
	for _, name := range []string{"Alpha", "Beta"} {
		var p bot.Project
		d.must(t, "POST", "/api/projects", map[string]string{"name": name}, &p, 201)
		c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
		sessions = append(sessions, c)
		w := c.watch()
		w.until(t, "empty Project notices", func(tr *transcript) bool {
			return len(tr.noticeEvents) == 1 && len(tr.noticeEvents[0].Notifications) == 0
		})
		c.send(`notify_user {"content":"` + name + `"}`)
		waitTimelineNotice(t, w, name, false)
		waitTimelineNotice(t, c.watch(), name, true)
		eventually(t, "Project result is unread", func() (bool, any) {
			row := d.boardSession(t, c.id)
			return row != nil && row.State == "done" && row.Title == name, row
		})
		if count(t, conn, "SELECT count(*) FROM outbox_messages WHERE session_id=? AND (channel <> 'web' OR body <> ?)", c.id, name) != 0 {
			t.Fatal("notice left its Project")
		}
	}
	d.must(t, "POST", fmt.Sprintf("/api/bots/coordinator/sessions/%d/seen", sessions[0].id), nil, nil, 204)
	eventually(t, "only Alpha is read", func() (bool, any) {
		a, b := d.boardSession(t, sessions[0].id), d.boardSession(t, sessions[1].id)
		return a == nil && b != nil && b.State == "done", []any{a, b}
	})
}

func TestUserChangesSessionWorkdirOnTheInheritedProjectRunner(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	setMachineModel(t, d, "bash")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Outbound", "workdir": bot.Workdir{RunnerID: m.envID}}, &p, 201)
	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	path := fmt.Sprintf("/api/bots/coordinator/sessions/%d", c.id)
	var view api.Session
	d.must(t, "GET", path, nil, &view)
	if view.RunnerId != nil || view.ProjectWorkdir == nil || view.ProjectWorkdir.RunnerID != m.envID {
		t.Fatal(view)
	}
	id := c.send("pwd")
	c.watch().until(t, "remote workspace", answered("bash: "+m.botWorkspace("coordinator")))
	conn := sessionDB(t, d)
	eventually(t, "first input settled", func() (bool, any) { s, _, _ := receiptState(t, conn, id); return s == "done", s })
	dir := filepath.Join(m.botWorkspace("coordinator"), "selected")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	d.must(t, "PUT", path+"/workdir", map[string]string{"cwd": dir, "expectedRunnerId": m.envID, "expectedEffectiveRunnerId": "local"}, nil, 409)
	d.must(t, "PUT", path+"/workdir", map[string]string{"cwd": dir, "expectedRunnerId": m.envID, "expectedEffectiveRunnerId": m.envID}, &view)
	if view.ProjectId == nil || *view.ProjectId != p.ID || view.RunnerId == nil || *view.RunnerId != m.envID || view.Cwd != dir {
		t.Fatal(view)
	}
	d.must(t, "PUT", path+"/runner", map[string]string{"runnerId": "local"}, nil, 409)
	m.disconnect()
	m.waitOnline(d, false)
	c.send("pwd")
	eventually(t, "selected Runner offline", func() (bool, any) { r := d.boardSession(t, c.id); return r != nil && r.State == "offline", r })
	d.must(t, "PUT", path+"/workdir", map[string]string{"cwd": ""}, nil, 409)
	m.connect(d)
	c.watch().until(t, "same Runner, new directory", answered("bash: "+dir))
}

func TestUserStopsOnlyTheObservedProjectTurn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "bash")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Stop"}, &p, 201)
	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	path := fmt.Sprintf("/api/bots/coordinator/sessions/%d", c.id)
	var view api.Session
	d.must(t, "GET", path, nil, &view)
	if view.Main || view.ProjectId == nil || *view.ProjectId != p.ID {
		t.Fatal(view)
	}
	c.send(taskGate(t, dir, "project-first"))
	waitTaskFile(t, filepath.Join(dir, "project-first.pid"))
	first := c.watch().activeRunTarget(t)
	c.send(taskGate(t, dir, "project-next"))
	d.must(t, "POST", path+"/abort", nil, nil, 400)
	abort := func(target string, status int) {
		t.Helper()
		d.must(t, "POST", path+"/abort?runTarget="+url.QueryEscape(target), nil, nil, status)
	}
	abort(first, 200)
	waitTaskPIDGone(t, filepath.Join(dir, "project-first.pid"))
	waitTaskFile(t, filepath.Join(dir, "project-next.pid"))
	next := c.watch().activeRunTarget(t)
	abort(first, 409)
	abort(next, 200)
	waitTaskPIDGone(t, filepath.Join(dir, "project-next.pid"))
}

func TestUserProjectMainReviewsWorkAcrossBots(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	d.setModel(t, "tool")
	assigneeMain := d.mainSession(t)
	var project, other bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &project, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &other, 201)
	var work api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"projectId": project.ID, "assigneeBotId": "default", "title": "Review", "status": "in_progress"}, &work, 201)
	waitQuiet(t, conn)
	submit := func() {
		t.Helper()
		taskTool(t, d, *work.ResponsibleSessionId, "task_update", map[string]string{"id": work.Key, "status": "in_review", "result": "Verified"})
		waitQuiet(t, conn)
	}
	submit()
	if n := count(t, conn, "SELECT count(*) FROM submissions WHERE session_id=? AND source='wake' AND id LIKE ?", project.MainSessionID, task.AttentionWakePrefix(work.Id, 1)+"review:%"); n != 1 {
		t.Fatalf("Project Main got %d review wakes, want 1", n)
	}
	accept := "task_update " + taskJSON(t, map[string]string{"id": work.Key, "status": "done"})
	for _, c := range []struct {
		bot string
		id  int64
	}{{"default", assigneeMain}, {"coordinator", other.MainSessionID}, {"default", *work.ResponsibleSessionId}} {
		if got := taskTurnForBot(t, d, c.bot, c.id, accept); !strings.Contains(got, "task action not allowed") {
			t.Fatalf("unrelated or delivery session %d: %s", c.id, got)
		}
	}
	taskTurnForBot(t, d, "coordinator", project.MainSessionID, "task_post "+taskJSON(t, map[string]string{"id": work.Key, "content": "Check again"}))
	waitQuiet(t, conn)
	if n := count(t, conn, "SELECT count(*) FROM tasks WHERE id=? AND status='in_progress' AND responsible_session_id=?", work.Id, *work.ResponsibleSessionId); n != 1 {
		t.Fatal("feedback did not resume the same delivery")
	}
	submit()
	taskTurnForBot(t, d, "coordinator", project.MainSessionID, accept)
	if n := count(t, conn, "SELECT count(*) FROM tasks WHERE id=? AND status='done' AND acceptance_result='Verified'", work.Id); n != 1 {
		t.Fatal("Project Main did not accept the result")
	}
}

func TestUserDelegatesTwoProjectsToOneCoder(t *testing.T) {
	t.Parallel()
	s := startBots(t)
	s.d.setModel(t, "spawn")
	q := sqlc.New(s.conn)
	shared := filepath.Join(s.dir, "memory", "agents", ".project-shared")
	writeFile(t, filepath.Join(shared, "bot-"+s.b.ID+".md"), "Coder summary")
	writeFile(t, filepath.Join(shared, "bot-coordinator.md"), "Coordinator summary")
	var deliveries []botSession
	var dirs []string
	for _, name := range []string{"Cherry", "Dex"} {
		dir := t.TempDir()
		var p bot.Project
		s.d.must(t, "POST", "/api/projects", map[string]any{"name": name, "instructions": "scope-" + name, "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
		parent := botSession{bots: s, bot: "coordinator", id: p.MainSessionID}
		child := parent.newChild(map[string]any{"bot": "Coder", "title": "Check", "message": "instructions"})
		c := botSession{bots: s, bot: s.b.ID, id: child.conversation(t)}
		c.watch().until(t, "Coder instructions", answeredWith("Instruction marker of Coder"))
		c.watch().until(t, "Project instructions", answeredWith("scope-"+name))
		waitResults(t, s.conn, parent.id, 1)
		memory := filepath.Join(s.dir, "memory", "agents", "project-"+p.ID)
		if err := os.MkdirAll(memory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(memory, "MEMORY.md"), []byte("private-"+name), 0600); err != nil {
			t.Fatal(err)
		}
		parent.newChild(map[string]any{"bot": "Coder", "title": "Memory", "message": "agent-memory"})
		rows := waitResults(t, s.conn, parent.id, 2)
		if !strings.Contains(rows[1].content, "private-"+name) {
			t.Fatal(rows[1].content)
		}
		parent.newChild(map[string]any{"bot": "Coder", "title": "Shared", "message": "memory"})
		rows = waitResults(t, s.conn, parent.id, 3)
		if !strings.Contains(rows[2].content, "Coder summary") || strings.Contains(rows[2].content, "Coordinator summary") {
			t.Fatal(rows[2].content)
		}
		parent.newChild(map[string]any{"bot": "Coder", "title": "Workdir", "message": "pwd", "provider": "faux", "modelId": "bash"})
		rows = waitResults(t, s.conn, parent.id, 4)
		if got := resultBody(t, rows[3].content)["answer"]; got != "bash: "+dir {
			t.Fatalf("Coder workdir = %v", got)
		}
		s.d.must(t, "PUT", fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", parent.id), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
		parent.send("task_new " + taskJSON(t, map[string]string{"title": "Same work", "assigneeBotId": s.b.ID, "status": "in_progress"}))
		eventually(t, "one delivery in the source Project", func() (bool, any) {
			n := count(t, s.conn, "SELECT count(*) FROM tasks t JOIN sessions c ON c.id=t.responsible_session_id WHERE t.project_id=? AND c.project_id=t.project_id AND c.bot_id=? AND t.title='Same work' AND c.runner_id='local' AND c.cwd=?", p.ID, s.b.ID, dir)
			return n == 1, n
		})
		var taskID string
		var delivery int64
		if err := s.conn.QueryRowContext(t.Context(), "SELECT id,responsible_session_id FROM tasks WHERE project_id=?", p.ID).Scan(&taskID, &delivery); err != nil {
			t.Fatal(err)
		}
		waitQuiet(t, s.conn)
		var old string
		if err := s.conn.QueryRowContext(t.Context(), "SELECT id FROM submissions WHERE session_id=? AND source='task' LIMIT 1", delivery).Scan(&old); err != nil {
			t.Fatal(err)
		}
		if bound, err := q.TaskForScopedReceipt(t.Context(), old); err != nil || bound.ID != taskID {
			t.Fatal(bound.ID, err)
		}
		for _, assignee := range []string{"coordinator", s.b.ID} {
			var moved api.TaskSummary
			s.d.must(t, "PATCH", "/api/tasks/"+taskID, map[string]string{"assigneeBotId": assignee}, &moved)
			if moved.ProjectId == nil || *moved.ProjectId != p.ID || moved.ResponsibleSessionId == nil {
				t.Fatal(moved)
			}
			sessionID := *moved.ResponsibleSessionId
			if sessionID == p.MainSessionID || (assignee == s.b.ID) != (sessionID == delivery) {
				t.Fatalf("wrong delivery for %s: %d", assignee, sessionID)
			}
			waitQuiet(t, s.conn)
			if assignee == "coordinator" {
				id := parent.send("task_update " + taskJSON(t, map[string]string{"id": taskID, "status": "in_review", "result": "wrong session"}))
				if got := waitSettled(t, s.conn, id); !strings.Contains(got, "task action not allowed") {
					t.Fatalf("Project Main submitted delivery: %s", got)
				}
			}
		}
		if _, err := q.TaskForScopedReceipt(t.Context(), old); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("retired result is still eligible: %v", err)
		}
		s.d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/settings", s.b.ID, delivery), map[string]string{"provider": "faux", "modelId": "memory", "thinkingLevel": "off"}, nil)
		if got := taskTurnForBot(t, s.d, s.b.ID, delivery, "Check shared experience"); !strings.Contains(got, "Coder summary") || strings.Contains(got, "Coordinator summary") {
			t.Fatal(got)
		}
		deliveries = append(deliveries, botSession{bots: s, bot: s.b.ID, id: delivery})
		dirs = append(dirs, dir)
	}
	// Hold both deliveries until direct chat has answered on the same Bot.
	for i, c := range deliveries {
		s.d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/settings", c.bot, c.id), map[string]string{"provider": "faux", "modelId": "bash", "thinkingLevel": "off"}, nil)
		c.send("pwd > actual-dir; " + taskGate(t, dirs[i], "work"))
		waitTaskFile(t, filepath.Join(dirs[i], "work.pid"))
		if got := strings.TrimSpace(waitTaskFile(t, filepath.Join(dirs[i], "actual-dir"))); got != dirs[i] {
			t.Fatalf("delivery %d ran in %s", c.id, got)
		}
	}
	direct := s.echoSession(s.b.ID, "direct")
	if n := count(t, s.conn, "SELECT count(*) FROM sessions WHERE id=? AND project_id IS NULL", direct.id); n != 1 {
		t.Fatal("direct chat inherited a Project")
	}
	if n := count(t, s.conn, "SELECT count(DISTINCT session_id) FROM submissions WHERE session_id IN (?,?) AND status='pending' AND admitted_at IS NOT NULL", deliveries[0].id, deliveries[1].id); n != 2 {
		t.Fatalf("concurrent deliveries = %d", n)
	}
	for _, dir := range dirs {
		releaseResultGate(t, dir, "work")
	}
	waitQuiet(t, s.conn)
	if n := count(t, s.conn, "SELECT count(*) FROM submissions WHERE source='child'"); n != 8 {
		t.Fatalf("expected only the eight delegated results, got %d", n)
	}
}

func TestUserRetriesProjectFork(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Cherry"}, &p, 201)
	parent := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	parent.send("source")
	w := parent.watch()
	w.until(t, "source answer", answered("echo: source"))
	body := map[string]any{"id": uuid.NewV7().String(), "entryId": findItem(t, &w.tr, "assistant", "echo: source").EntryID}
	var id int64
	for range 2 {
		var out struct {
			SessionID int64 `json:"sessionId"`
		}
		d.must(t, "POST", fmt.Sprintf("/api/bots/coordinator/sessions/%d/fork", parent.id), body, &out, 201)
		if id != 0 && id != out.SessionID {
			t.Fatal("duplicate fork")
		}
		id = out.SessionID
	}
	var view api.Session
	d.must(t, "GET", fmt.Sprintf("/api/bots/coordinator/sessions/%d", id), nil, &view)
	if view.ProjectId == nil || *view.ProjectId != p.ID || view.Main || view.Title != "Cherry (fork)" {
		t.Fatal(view)
	}
	fork := botSession{bots: parent.bots, bot: parent.bot, id: id}
	fork.send("follow-up")
	fork.watch().until(t, "fork answer", answered("echo: follow-up"))
	// A fork in the same Project is an ordinary chat, even on the Coordinator.
	d.must(t, "PUT", fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", id), map[string]string{"provider": "faux", "modelId": "section"}, nil)
	if !strings.Contains(taskTurnForBot(t, d, fork.bot, id, "work-loop"), "<work-loop>") {
		t.Error("Project fork lost its Work role")
	}
}

func TestUserDirectChatSkipsEmptyProjectSession(t *testing.T) {
	t.Parallel()
	s := startBots(t)
	var p bot.Project
	s.d.must(t, "POST", "/api/projects", map[string]string{"name": "Cherry"}, &p, 201)
	q := sqlc.New(controlWriteDB(t, s.dir))
	empty, err := q.EnsureSession(t.Context(), sqlc.EnsureSessionParams{BotID: s.b.ID, ChannelKey: "chat:" + uuid.NewV7().String(), ProjectID: sql.NullString{String: p.ID, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	var first, again api.Session
	for _, out := range []*api.Session{&first, &again} {
		s.d.must(t, "POST", "/api/bots/"+s.b.ID+"/sessions", nil, out, 201)
	}
	if first.Id == empty.ID || first.ProjectId != nil || again.Id != first.Id {
		t.Fatal(empty.ID, first.Id, again.Id)
	}
}

func TestUserMainCannotDispatchToProjectFork(t *testing.T) {
	t.Parallel()
	s := startBots(t)
	var p bot.Project
	s.d.must(t, "POST", "/api/projects", map[string]string{"name": "Cherry"}, &p, 201)
	parent := botSession{bots: s, bot: "coordinator", id: p.MainSessionID}
	parent.send("source")
	w := parent.watch()
	w.until(t, "project answer", answered("echo: source"))
	var fork struct {
		SessionID int64 `json:"sessionId"`
	}
	s.d.must(t, "POST", fmt.Sprintf("/api/bots/coordinator/sessions/%d/fork", parent.id), map[string]any{"entryId": findItem(t, &w.tr, "assistant", "echo: source").EntryID}, &fork, 201)
	main := botSession{bots: s, bot: "default", id: s.d.mainSession(t)}
	s.d.setModel(t, "spawn")
	send := func(id int64) string {
		return main.call("session_send", map[string]any{"id": fmt.Sprint(id), "message": "independent request"})
	}
	got := send(fork.SessionID)
	waitQuiet(t, s.conn)
	if !strings.Contains(got, "session not found") || count(t, s.conn, "SELECT count(*) FROM submissions WHERE session_id=? AND session_sender_id=?", fork.SessionID, main.id) != 0 || len(resultRows(t, s.conn, main.id)) != 0 {
		t.Fatalf("project fork dispatch = %s, Main results = %d", got, len(resultRows(t, s.conn, main.id)))
	}
	direct := s.echoSession("coordinator", "direct")
	toolJSON(t, send(direct.id), &childRef{})
	rows := waitResults(t, s.conn, main.id, 1)
	if answer := resultBody(t, rows[0].content)["answer"]; answer != "echo: independent request" {
		t.Fatal(answer)
	}
}

func TestUserCrossBotCwdUsesProjectRunner(t *testing.T) {
	t.Parallel()
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), SSHProgram: ssh.SSHProgram})
	d.setModel(t, "spawn")
	coder := d.createCoder(t)
	var machine apiRunner
	d.must(t, "POST", "/api/settings/runners", map[string]any{"name": "remote-box", "kind": "ssh", "config": map[string]string{"host": "remote.internal", "user": "dev"}}, &machine, 201)
	d.must(t, "POST", "/api/settings/runners/"+machine.ID+"/test", nil, nil)
	reloadBot(t, d)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Remote", "workdir": bot.Workdir{RunnerID: machine.ID}}, &p, 201)
	s := &bots{t: t, d: d, conn: sessionDB(t, d)}
	parent := botSession{bots: s, bot: "coordinator", id: p.MainSessionID}
	args := func(cwd string) map[string]any {
		return map[string]any{"bot": coder.ID, "title": "Directory", "cwd": cwd, "provider": "faux", "modelId": "bash", "message": "pwd"}
	}
	// Only the SSH Runner has this directory under its home.
	name := uuid.NewV7().String()
	remote := filepath.Join(ssh.RemoteHome, name)
	if err := os.Mkdir(remote, 0700); err != nil {
		t.Fatal(err)
	}
	child := parent.newChild(args("~/" + name))
	row, err := sqlc.New(s.conn).GetSession(t.Context(), child.conversation(t))
	if err != nil || row.RunnerID != machine.ID || row.Cwd != remote || row.ProjectID.String != p.ID {
		t.Fatal(row.RunnerID, row.Cwd, row.ProjectID, err)
	}
	if answer := resultBody(t, waitResults(t, s.conn, parent.id, 1)[0].content)["answer"]; answer != "bash: "+remote {
		t.Fatal(answer)
	}
	direct := s.session("default")
	if got := direct.call("session_new", args("~/"+name)); !strings.Contains(got, "directory is unavailable") {
		t.Fatalf("local validation: %s", got)
	}
	local := t.TempDir()
	direct.newChild(args(local))
	if answer := resultBody(t, waitResults(t, s.conn, direct.id, 1)[0].content)["answer"]; answer != "bash: "+local {
		t.Fatal(answer)
	}
}

func TestUserKeepsProjectHistoryWithinProject(t *testing.T) {
	t.Parallel()
	// Given two Projects with the same Coordinator and Coder, and a private Coder chat.
	s := startBots(t)
	s.d.setModel(t, "spawn")
	create := func(name string) (bot.Project, botSession, botSession) {
		t.Helper()
		var p bot.Project
		s.d.must(t, "POST", "/api/projects", map[string]string{"name": name}, &p, 201)
		main := botSession{bots: s, bot: "coordinator", id: p.MainSessionID}
		ref := main.newChild(map[string]any{"bot": "Coder", "title": name, "message": "needle " + name, "provider": "faux", "modelId": "echo"})
		waitResults(t, s.conn, main.id, 1)
		return p, main, botSession{bots: s, bot: s.b.ID, id: ref.conversation(t)}
	}
	p, main, child := create("Alpha")
	waitSettled(t, s.conn, child.send("second"))
	_, other, foreign := create("Beta")
	private := s.echoSession(s.b.ID, "needle private")
	var task api.TaskSummary
	s.d.must(t, "POST", "/api/tasks", map[string]string{"projectId": p.ID, "title": "Inspect", "assigneeBotId": s.b.ID, "status": "in_progress"}, &task, 201)
	waitQuiet(t, s.conn)
	delivery := botSession{bots: s, bot: s.b.ID, id: *task.ResponsibleSessionId}
	// Newer private and foreign matches cannot consume the search limit.
	for _, target := range []string{"all", fmt.Sprint(foreign.id), fmt.Sprint(private.id)} {
		var out struct {
			Matches []searchMatch `json:"matches"`
		}
		toolJSON(t, main.call("session_search", map[string]any{"bot": "Coder", "session": target, "query": "needle", "limit": 1}), &out)
		if target == "all" {
			if len(out.Matches) != 1 || out.Matches[0].Session != fmt.Sprint(child.id) {
				t.Errorf("search all: %v", out)
			}
		} else if len(out.Matches) != 0 {
			t.Errorf("search %s: %v", target, out)
		}
	}
	// When the delivery Session reads across Bots, only its own Project is visible.
	s.d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/settings", delivery.bot, delivery.id), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
	for _, target := range []botSession{main, foreign, private} {
		got := taskTurnForBot(t, s.d, delivery.bot, delivery.id, "session_read "+taskJSON(t, map[string]string{"id": fmt.Sprint(target.id)}))
		if target == main {
			if !strings.HasPrefix(got, "tool: ") {
				t.Fatal(got)
			}
		} else if !strings.HasPrefix(got, "tool error:") || !strings.Contains(got, "session not found") {
			t.Errorf("delivery read %d: %.100s", target.id, got)
		}
	}

	// Then Project Main and its child have the same boundary.
	s.d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/settings", child.bot, child.id), map[string]string{"provider": "faux", "modelId": "spawn", "thinkingLevel": "off"}, nil)
	for _, caller := range []botSession{main, child} {
		for _, target := range []botSession{other, foreign, private} {
			got := caller.call("session_read", map[string]any{"id": fmt.Sprint(target.id)})
			if !strings.HasPrefix(got, "spawn error") || !strings.Contains(got, "not found") {
				t.Errorf("%d read %d: %.100s", caller.id, target.id, got)
			}
		}
		var list struct {
			Sessions []childRef `json:"sessions"`
		}
		toolJSON(t, caller.call("session_list", map[string]any{"bot": "all", "scope": "all"}), &list)
		visible := map[string]bool{fmt.Sprint(main.id): true, fmt.Sprint(child.id): true, fmt.Sprint(delivery.id): true}
		for _, row := range list.Sessions {
			if !visible[row.ID] {
				t.Errorf("%d listed %s", caller.id, row.ID)
			}
			delete(visible, row.ID)
		}
		if len(visible) > 0 {
			t.Fatalf("missing sessions: %v", visible)
		}
		var page readPage
		toolJSON(t, caller.call("session_read", map[string]any{"id": fmt.Sprint(main.id), "limit": 1}), &page)
		if len(page.Turns) != 1 || page.Next == "" {
			t.Fatal(page)
		}
		var older readPage
		toolJSON(t, caller.call("session_read", map[string]any{"id": fmt.Sprint(main.id), "before": page.Next, "limit": 1}), &older)
		if len(older.Turns) != 1 || older.Turns[0].Turn == page.Next {
			t.Fatal(older)
		}
	}
	global := botSession{bots: s, bot: "default", id: s.d.mainSession(t)}
	var allowed readPage
	toolJSON(t, global.call("session_read", map[string]any{"id": fmt.Sprint(foreign.id)}), &allowed)
	if len(allowed.Turns) == 0 {
		t.Fatal("Bot Main lost access")
	}
}

func TestUserSelectsProjectIndependentlyOfBot(t *testing.T) {
	t.Parallel()
	s := startBots(t)
	var a, b bot.Project
	s.d.must(t, "POST", "/api/projects", map[string]string{"name": "Alpha"}, &a, 201)
	s.d.must(t, "POST", "/api/projects", map[string]string{"name": "Beta"}, &b, 201)
	for _, botID := range []string{"coordinator", s.b.ID} {
		path := "/api/bots/" + botID + "/sessions"
		ids := map[int64]string{}
		for _, project := range []string{a.ID, b.ID, "", a.ID} {
			var c, read api.Session
			s.d.must(t, "POST", path, map[string]string{"projectId": project}, &c, 201)
			s.d.must(t, "GET", fmt.Sprintf("%s/%d", path, c.Id), nil, &read)
			if old, ok := ids[c.Id]; ok && old != project {
				t.Fatal("reused across projects")
			}
			ids[c.Id] = project
			var created api.TaskSummary
			s.d.must(t, "POST", "/api/tasks", map[string]string{"title": "Test", "projectId": project, "assigneeBotId": botID}, &created, 201)
			for _, got := range []*string{c.ProjectId, read.ProjectId, created.ProjectId} {
				if project == "" && got != nil || project != "" && (got == nil || *got != project) {
					t.Fatal(project, got)
				}
			}
		}
		for _, bad := range []any{nil, 123, "  ", "missing"} {
			code := 400
			if bad == "missing" {
				code = 404
			}
			s.d.must(t, "POST", path, map[string]any{"projectId": bad}, nil, code)
			s.d.must(t, "POST", "/api/tasks", map[string]any{"projectId": bad, "title": "Test", "assigneeBotId": botID}, nil, 400)
		}
	}
}

func TestUserProjectToolBoundaryAndNewChildLocation(t *testing.T) {
	t.Parallel()
	s := startBots(t)
	s.d.setModel(t, "spawn")
	var a, b bot.Project
	old, next := t.TempDir(), t.TempDir()
	s.d.must(t, "POST", "/api/projects", map[string]any{"name": "Alpha", "workdir": bot.Workdir{RunnerID: "local", Path: old}}, &a, 201)
	s.d.must(t, "POST", "/api/projects", map[string]string{"name": "Beta"}, &b, 201)
	parent := botSession{bots: s, bot: "coordinator", id: a.MainSessionID}
	for _, bad := range []any{"", b.ID, nil, " ", 42} {
		parent.call("session_new", map[string]any{"projectId": bad, "title": "Rejected", "message": "echo rejected", "modelId": "echo", "provider": "faux"})
	}
	if n := count(t, s.conn, "SELECT count(*) FROM sessions WHERE parent_id=?", parent.id); n != 0 {
		t.Fatal(n)
	}
	s.d.must(t, "PATCH", "/api/projects/"+a.ID, map[string]any{"workdir": bot.Workdir{RunnerID: "local", Path: next}}, nil)
	for i, target := range []string{"coordinator", s.b.ID} {
		parent.newChild(map[string]any{"bot": target, "projectId": a.ID, "title": "Directory", "message": "pwd", "provider": "faux", "modelId": "bash"})
		rows := waitResults(t, s.conn, parent.id, i+1)
		if got := resultBody(t, rows[i].content)["answer"]; got != "bash: "+next {
			t.Fatal(got)
		}
	}
	s.d.must(t, "PUT", fmt.Sprintf("/api/bots/coordinator/sessions/%d/settings", parent.id), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
	for _, choice := range []any{"", b.ID, nil, " ", 42, a.ID} {
		waitSettled(t, s.conn, parent.send("task_new "+taskJSON(t, map[string]any{"title": "Project boundary", "projectId": choice})))
	}
	if n := count(t, s.conn, "SELECT count(*) FROM tasks"); n != 1 {
		t.Fatal(n)
	}
	if n := count(t, s.conn, "SELECT count(*) FROM tasks WHERE project_id=?", a.ID); n != 1 {
		t.Fatal(n)
	}
}

func TestUserEditsProjectWhileFirstInputWaitsForRunner(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	d := startDex(t, data, "")
	m := enrollMachine(t, d)
	m.connect(d)
	setMachineModel(t, d, "bash")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Remote", "workdir": bot.Workdir{RunnerID: m.envID}}, &p, 201)
	m.disconnect()
	m.waitOnline(d, false)
	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	c.send("pwd")
	d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]any{"workdir": bot.Workdir{}}, nil)
	d.stop()
	d = startDex(t, data, "")
	var pending api.Session
	d.must(t, "GET", fmt.Sprintf("/api/bots/coordinator/sessions/%d", p.MainSessionID), nil, &pending)
	if pending.RunnerId == nil || *pending.RunnerId != m.envID || pending.Cwd != "" {
		t.Fatal(pending)
	}
	m.connect(d)
	c.bots.d = d
	c.watch().until(t, "original Runner after restart", answered("bash: "+m.botWorkspace("coordinator")))
	var fresh api.Session
	d.must(t, "POST", "/api/bots/coordinator/sessions", map[string]string{"projectId": p.ID}, &fresh, 201)
	if got := taskTurnForBot(t, d, "coordinator", fresh.Id, "pwd"); got != "bash: "+filepath.Join(data, "agents", "coordinator", "workspace") {
		t.Fatal(got)
	}
}

func TestUserOutsideProjectCannotEnterItThroughCreationTools(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	main := d.mainSession(t)
	var a bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Alpha"}, &a, 201)
	conn := sessionDB(t, d)
	before := count(t, conn, "SELECT count(*) FROM sessions")
	if got := taskTurn(t, d, main, "session_new "+taskJSON(t, map[string]string{"projectId": a.ID, "title": "Rejected", "message": "echo rejected"})); !strings.Contains(got, "invalid session request") {
		t.Fatal(got)
	}
	if got := taskTurn(t, d, main, "task_new "+taskJSON(t, map[string]string{"projectId": a.ID, "title": "Rejected"})); !strings.Contains(got, "task action not allowed") {
		t.Fatal(got)
	}
	if count(t, conn, "SELECT count(*) FROM sessions") != before || count(t, conn, "SELECT count(*) FROM tasks") != 0 {
		t.Fatal("rejected creation left a Session or Task")
	}
}

func requireCoordinatorReadOnly(t *testing.T, d *dex, method, path string, body any) {
	t.Helper()
	var response api.Error
	d.must(t, method, path, body, &response, 400)
	if !strings.Contains(response.Error, "Coordinator is read-only") {
		t.Fatalf("%s %s: %s", method, path, response.Error)
	}
}

func TestSharedCoordinatorReadOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	d := startDex(t, root, "")
	d.setModel(t, "echo")
	var a, b bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "A"}, &a, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "B"}, &b, 201)
	d.must(t, "PATCH", "/api/projects/"+a.ID, map[string]string{"instructions": "A only"}, nil)
	requireCoordinatorReadOnly(t, d, "PUT", "/api/bots/coordinator", apiBot{Name: "A", Provider: "faux", ModelID: "shout"})
	const path = "/api/bots/coordinator"
	if status, raw := putAvatarImage(t, d, "coordinator", pngImage(t)); status != 400 || !strings.Contains(string(raw), "Coordinator is read-only") {
		t.Fatal(status, string(raw))
	}
	d.must(t, "GET", path+"/avatar-image", nil, nil, 404)
	requireCoordinatorReadOnly(t, d, "PUT", path+"/tool-models", map[string]string{"slot": "image", "provider": "", "modelId": ""})
	requireCoordinatorReadOnly(t, d, "PUT", path+"/notification-targets", map[string]string{"targetId": ""})
	requireCoordinatorReadOnly(t, d, "PUT", path+"/vault", map[string]string{"scope": "agent", "name": "TEST", "value": "synthetic"})
	requireCoordinatorReadOnly(t, d, "POST", path+"/integrations/skills", map[string]string{"name": "release", "content": "---\ndescription: Release\n---\n"})
	requireCoordinatorReadOnly(t, d, "POST", path+"/integrations/mcp", map[string]string{"name": "docs", "url": "https://example.com/mcp"})
	requireCoordinatorReadOnly(t, d, "PUT", path+"/integrations/plugin-tools", map[string]any{"tools": []string{}})
	if got := taskTool(t, d, d.mainSession(t), "bot_update", map[string]string{"bot": "Coordinator", "instructions": "A only"}); !strings.Contains(got, "read-only") {
		t.Fatal(got)
	}
	d.stop()
	d = startDex(t, root, "")
	var saved bot.Bot
	d.must(t, "GET", path, nil, &saved)
	if !saved.SettingsReadOnly || saved.Name != "Coordinator" || saved.Instructions != "" || saved.Avatar != "" {
		t.Fatal(saved)
	}
	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: b.MainSessionID}
	c.send("probe")
	c.watch().until(t, "B retains model", answered("echo: probe"))
}

func TestCoordinatorMemoryAndSkills(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	var main sessionListItem
	d.must(t, "GET", "/api/bots/coordinator/sessions/main", nil, &main)
	for _, input := range []string{
		`memory_write {"scope":"bot","path":"note.md","content":"blocked"}`,
		`memory_write {"path":"agents/coordinator/note.md","content":"blocked"}`,
		`memory_write {"scope":"bot_summary","path":"SUMMARY.md","content":"blocked"}`,
		`skill_write {"path":"agent/guide/SKILL.md","content":"blocked"}`,
		`mcp_server_set {"level":"agent","name":"guide","config":{"disabled":true}}`,
	} {
		if got := taskTurnForBot(t, d, "coordinator", main.ID, input); !strings.Contains(got, "read-only") {
			t.Fatalf("%s: %s", input, got)
		}
	}
	taskTurnForBot(t, d, "coordinator", p.MainSessionID, `memory_write {"scope":"project","path":"note.md","content":"Atlas only"}`)
	if got := taskTurnForBot(t, d, "coordinator", p.MainSessionID, `memory_read {"scope":"project","path":"note.md"}`); !strings.Contains(got, "Atlas only") {
		t.Fatal(got)
	}
}

func TestUserMeasuresProjectPrompt(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{"", "Delegate coding to Coder.", "Delegate only if benefits exceed costs."} {
		t.Run(fmt.Sprintf("policy%d", len(policy)), func(t *testing.T) {
			t.Parallel()
			// Given a Project with a shared preference and private financial notes.
			dir, repo := t.TempDir(), t.TempDir()
			d := startDex(t, dir, "")
			requests := registerCLITestAPI(t, d, nil)
			d.must(t, "PUT", "/api/bots/default", apiBot{Name: "Dex", Provider: "cli-test-api", ModelID: "test-api", Instructions: "Usually open a PR."}, nil)
			var p bot.Project
			d.must(t, "POST", "/api/projects", map[string]any{"name": "Go", "instructions": policy, "workdir": bot.Workdir{RunnerID: "local", Path: repo}}, &p, 201)
			writeFile(t, filepath.Join(repo, "AGENTS.md"), "Require current task authorization to publish.")
			root := filepath.Join(dir, "memory")
			writeFile(t, filepath.Join(root, "MEMORY.md"), "private-finance")
			writeFile(t, filepath.Join(root, "agents", ".project-shared", "global.md"), "Prefer Chinese")
			writeFile(t, filepath.Join(root, "agents", "project-"+p.ID, "MEMORY.md"), "Go checks")
			for _, name := range []string{"archify", "diagram-design", "dex-design"} {
				writeSkill(t, filepath.Join(repo, ".agents", "skills"), name, "description: "+map[string]string{"archify": "Trace code flows", "diagram-design": "Standalone diagrams", "dex-design": "Design Dex UI"}[name])
			}
			c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
			// When the Owner changes publication authority on the follow-up.
			for _, msg := range []string{"Fix Go locally.", "Publish this fix as a PR."} {
				c.send(msg)
				system, _, _ := dexSkillRequest(t, requests)
				c.watch().until(t, "reply", func(tr *transcript) bool { return !tr.running && answeredWith("API reply")(tr) })
				// Then policy and scope survive both requests.
				assertProjectMainGuidance(t, system)
				for _, marker := range []string{policy, "Prefer Chinese", "Go checks", "Require current task authorization", "Trace code flows", "Standalone diagrams"} {
					if !strings.Contains(system, marker) {
						t.Errorf("missing %q", marker)
					}
				}
				if strings.Contains(system, "private-finance") {
					t.Error("private memory crossed into Project")
				}
			}
		})
	}
}

func assertProjectMainGuidance(t *testing.T, prompt string) {
	t.Helper()
	_, tail, _ := strings.Cut(prompt, "<memory-rules>")
	rules, _, _ := strings.Cut(tail, "</memory-rules>")
	if strings.Count(prompt, prompts.ProjectMemoryRole()) != 1 || !strings.Contains(rules, prompts.ProjectMemoryRole()) {
		t.Error("Project policy must appear once in memory-rules")
	}
	if !strings.Contains(prompt, "<front-desk>") || strings.Contains(prompt, "<work-loop>") ||
		!strings.Contains(prompt, "<coordinator>") ||
		!strings.Contains(prompt, "use task_post to request changes") {
		t.Error("Project Main missing front-desk acceptance guidance")
	}
}

func TestUserRunsProjectMainOffline(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	src := strings.Replace(dexoarFixtureScript, `{ mcpTransports: ["stdio"] }`, `{ mcpTransports: [] }`, 1)
	d.app.SetDexOARScript(writeTestDexOAR(t, src))
	d.must(t, "PUT", cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default"}}, nil)
	d.must(t, "PUT", "/api/bots/default", apiBot{Name: "Dex", Provider: cliProviderID, ModelID: "default"}, nil)
	dir := t.TempDir()
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Offline", "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
	c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	waitSettled(t, sessionDB(t, d), c.send("project offline"))
	prompt := cliSystemPrompt(t, dir)
	if !strings.Contains(prompt, "front desk for Main") || strings.Contains(prompt, "task_post") || strings.Contains(prompt, "task_update") {
		t.Error("offline Project Main needs the tool-free Main role")
	}
}

func TestUserKeepsProjectDeliveryRole(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	requests := registerCLITestAPI(t, d, nil)
	d.must(t, "PUT", "/api/bots/default", apiBot{Name: "Dex", Provider: "cli-test-api", ModelID: "test-api"}, nil)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Delivery"}, &p, 201)
	var work api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"projectId": p.ID, "assigneeBotId": "default", "title": "Review", "status": "in_progress"}, &work, 201)
	waitQuiet(t, sessionDB(t, d))
	system, _, _ := dexSkillRequest(t, requests)
	if !strings.Contains(system, "<task-delivery>") || strings.Contains(system, "<work-loop>") || strings.Contains(system, "<front-desk>") {
		t.Error("Project delivery lost its delivery role")
	}
}
