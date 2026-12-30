package app_test

import (
	"fmt"
	"sync"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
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
	d.must(t, "POST", fmt.Sprintf("/api/bots/coordinator/sessions/%d/messages", first.MainSessionID), map[string]string{"id": uuid.NewV7().String(), "text": "no execution"}, nil, 400)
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
	if existing.Name != "Existing" || existing.ModelID != "echo" {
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
	if p.Workdir == nil || p.Workdir.Path != dir || p.Icon != "A" || p.Description != "desc" || p.Instructions != "instructions" {
		t.Fatal(p)
	}
	var edited bot.Project
	d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]any{"workdir": bot.Workdir{}}, &edited)
	if edited.Workdir != nil || edited.Name != p.Name || edited.MainSessionID != p.MainSessionID {
		t.Fatal(edited)
	}
}
