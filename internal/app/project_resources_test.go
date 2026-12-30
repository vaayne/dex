package app_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
)

func TestUserSchedulesProjectResources(t *testing.T) {
	t.Parallel()
	// Given a project with a real workdir and a file for the scheduled turn.
	data := t.TempDir()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: data, AutomationCheck: 100 * time.Millisecond})
	d.setModel(t, "tool")
	writeFile(t, filepath.Join(data, "agents", "default", "workspace", "brief.md"), "release")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Atlas", "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
	body := map[string]any{"projectId": p.ID, "name": "Brief", "prompt": `artifact_publish {"path":"brief.md"}`, "schedule": map[string]any{"kind": "once", "at": time.Now().Add(time.Second).UnixMilli()}, "timeZone": "UTC", "session": "reuse", "enabled": true}
	var a automationInfo
	d.must(t, "POST", routinesPath, body, &a, 201)
	// When the clock fires and the Owner repeats the run, both versions keep the source.
	var run runInfo
	eventually(t, "scheduled artifact", func() (bool, any) {
		runs := d.runs(t, a.ID)
		if len(runs) == 1 {
			run = runs[0]
		}
		return run.SessionID != 0 && run.Status != "running", runs
	})
	again := d.runNow(t, a.ID)
	result := settledRoutine(t, d, a.ID, again.ID)
	if again.SessionID != run.SessionID || result.Cwd != dir {
		t.Fatalf("first=%+v second=%+v", run, result)
	}
	var files struct {
		Artifacts []api.Artifact `json:"artifacts"`
	}
	d.must(t, "GET", "/api/artifacts?projectId="+p.ID+"&botId=default", nil, &files)
	if len(files.Artifacts) != 1 || files.Artifacts[0].Version != 2 || files.Artifacts[0].SessionId != run.SessionID {
		t.Fatalf("files=%+v run=%+v", files, result)
	}
	// Then a new Session has the same project, and an update cannot drop the project.
	body["schedule"] = map[string]any{"kind": "every", "minutes": 5}
	body["session"] = "new"
	body["prompt"] = `task_new {"title":"Prepare release"}`
	delete(body, "projectId")
	d.must(t, "PUT", routinesPath+"/"+a.ID, body, nil, 400)
	body["projectId"] = p.ID
	d.must(t, "PUT", routinesPath+"/"+a.ID, body, nil)
	next := d.runNow(t, a.ID)
	settledRoutine(t, d, a.ID, next.ID)
	var board api.TaskList
	d.must(t, "GET", "/api/tasks?projectId="+p.ID+"&botId=default", nil, &board)
	if next.SessionID == run.SessionID || len(board.Tasks) != 1 || board.Tasks[0].Title != "Prepare release" {
		t.Fatalf("tasks=%+v next=%+v", board, next)
	}
}

func TestUserBindsProjectScheduleOnlyToSameBotAndProject(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var p, other bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Other"}, &other, 201)
	const path = "/api/bots/coordinator/automations"
	body := boundRoutine(p.MainSessionID, "check")
	d.must(t, "POST", path, body, nil, 400)
	body["projectId"] = other.ID
	d.must(t, "POST", path, body, nil, 400)
	body["projectId"] = p.ID
	d.must(t, "POST", routinesPath, body, nil, 400)
	var a automationInfo
	d.must(t, "POST", path, body, &a, 201)
	var run runInfo
	d.must(t, "POST", path+"/"+a.ID+"/run", nil, &run, 202)
	if run.SessionID != p.MainSessionID {
		t.Fatal(run)
	}
	body = boundRoutine(d.mainSession(t), "check")
	body["projectId"] = p.ID
	d.must(t, "POST", routinesPath, body, nil, 400)
}

func TestUserSkipsChangedProjectBindingAfterRestart(t *testing.T) {
	t.Parallel()
	// Given a valid schedule whose saved target no longer belongs to its Project.
	data := t.TempDir()
	d := startDex(t, data, "")
	d.setModel(t, "echo")
	var p, other bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Other"}, &other, 201)
	const path = "/api/bots/coordinator/automations"
	body := boundRoutine(p.MainSessionID, "check")
	body["projectId"] = p.ID
	var a automationInfo
	d.must(t, "POST", path, body, &a, 201)
	conn := sessionDB(t, d)
	d.stop()
	if _, err := conn.ExecContext(t.Context(), "UPDATE automations SET target_session_id=? WHERE id=?", other.MainSessionID, a.ID); err != nil {
		t.Fatal(err)
	}
	// When the Owner runs it after restart, the mismatch leaves a skip in the same history.
	d = startDex(t, data, "")
	var run runInfo
	d.must(t, "POST", path+"/"+a.ID+"/run", nil, &run, 202)
	var history struct {
		Runs []runInfo `json:"runs"`
	}
	d.must(t, "GET", path+"/"+a.ID+"/runs", nil, &history)
	if len(history.Runs) != 1 || history.Runs[0].ID != run.ID || run.Status != "skipped" || run.Reason == "" || run.SessionID != 0 {
		t.Fatalf("run=%+v history=%+v", run, history)
	}
}
