package app_test

import (
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/runner/runnertest"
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
	d.setModel(t, "tool")
	var p, other bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Other"}, &other, 201)
	const path = "/api/bots/coordinator/automations"
	body := boundRoutine(p.MainSessionID, `automation_report {"outcome":"unchanged","summary":"Main checked"}`)
	d.must(t, "POST", path, body, nil, 400)
	body["projectId"] = other.ID
	d.must(t, "POST", path, body, nil, 400)
	body["projectId"] = p.ID
	d.must(t, "POST", routinesPath, body, nil, 400)
	var a automationInfo
	d.must(t, "POST", path, body, &a, 201)
	main := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
	for range 2 {
		d.must(t, "GET", "/api/projects/"+p.ID, nil, nil)
		var run runInfo
		d.must(t, "POST", path+"/"+a.ID+"/run", nil, &run, 202)
		if run.SessionID != p.MainSessionID || run.Status != "running" {
			t.Fatal(run)
		}
		eventually(t, "bound run settled", func() (bool, any) {
			var history struct {
				Runs []routineRun `json:"runs"`
			}
			d.must(t, "GET", path+"/"+a.ID+"/runs", nil, &history)
			return len(history.Runs) > 0 && history.Runs[0].ID == run.ID && history.Runs[0].Status == "done" && history.Runs[0].Outcome == "unchanged" && history.Runs[0].SessionID == p.MainSessionID, history
		})
	}
	main.send("automation_list {}")
	main.watch().until(t, "project Main after two runs", answeredWith(a.ID))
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

func TestUserPinsAutomationDirectoryToCheckedProjectRunner(t *testing.T) {
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: ssh.SSHProgram})
	d.setModel(t, "bash")
	var remote apiRunner
	d.must(t, "POST", "/api/settings/runners", map[string]any{"name": "Remote", "kind": "ssh", "config": map[string]any{"host": "remote.internal", "user": "dev"}}, &remote, 201)
	for _, mode := range []string{"new", "reuse"} {
		t.Run(mode, func(t *testing.T) {
			// Given a Project on SSH, create one directory override and add another by editing a schedule.
			var p bot.Project
			d.must(t, "POST", "/api/projects", map[string]any{"name": mode, "workdir": bot.Workdir{RunnerID: remote.ID}}, &p, 201)
			body := map[string]any{"projectId": p.ID, "name": "Location", "prompt": `printf %s "${REMOTE_SSH_MARKER:-local}"`, "schedule": map[string]any{"kind": "every", "minutes": 5}, "timeZone": "UTC", "session": mode, "enabled": false}
			var dynamic, created, edited routineRunner
			d.must(t, "POST", routinesPath, body, &dynamic, 201)
			d.must(t, "POST", routinesPath, body, &edited, 201)
			body["cwd"] = ssh.RemoteHome
			d.must(t, "POST", routinesPath, body, &created, 201)
			d.must(t, "PUT", routinesPath+"/"+edited.ID, body, &edited)
			if created.RunnerID != remote.ID || edited.RunnerID != remote.ID || dynamic.RunnerID != "" {
				t.Fatalf("create=%+v edit=%+v inherit=%+v", created, edited, dynamic)
			}
			// When the Project moves to Local, only the schedule without an override follows it.
			d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]any{"workdir": bot.Workdir{RunnerID: "local"}}, nil)
			for _, a := range []routineRunner{created, edited, dynamic} {
				want := "bash: ssh-fake-ok"
				if a.ID == dynamic.ID {
					want = "bash: local"
				}
				run := d.runNow(t, a.ID)
				d.watch(t, run.SessionID).until(t, "schedule location", answered(want))
				settledRoutine(t, d, a.ID, run.ID)
			}
		})
	}
}

func TestUserSavesAutomationDirectoryOnInheritedOutboundRunner(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	setMachineModel(t, d, "bash")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Remote", "workdir": bot.Workdir{RunnerID: m.envID}}, &p, 201)
	// Given a directory visible to both test machines, the project determines where to check it.
	dir := t.TempDir()
	body := map[string]any{"projectId": p.ID, "name": "Report", "prompt": "pwd", "schedule": map[string]any{"kind": "every", "minutes": 5}, "timeZone": "UTC", "session": "new", "enabled": false, "cwd": dir, "runnerId": m.envID}
	d.must(t, "POST", routinesPath, body, nil, 400)
	body["runnerId"] = ""
	body["expectedEffectiveRunnerId"] = m.envID
	var saved routineRunner
	d.must(t, "POST", routinesPath, body, &saved, 201)
	if saved.RunnerID != m.envID || saved.Cwd != dir {
		t.Fatalf("saved=%+v", saved)
	}
	// When the Project changes after browsing, reject stale creation and edits.
	d.must(t, "PATCH", "/api/projects/"+p.ID, map[string]any{"workdir": bot.Workdir{RunnerID: "local"}}, nil)
	d.must(t, "POST", routinesPath, body, nil, 409)
	d.must(t, "PUT", routinesPath+"/"+saved.ID, body, nil, 409)
	var after routineRunner
	d.must(t, "GET", routinesPath+"/"+saved.ID, nil, &after)
	if after != saved {
		t.Fatalf("changed location: %+v", after)
	}
}

func TestUserCreatesMonitorInProject(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	var p bot.Project
	dir := t.TempDir()
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Atlas", "workdir": bot.Workdir{RunnerID: "local", Path: dir}}, &p, 201)
	got := taskTurnForBot(t, d, "coordinator", p.MainSessionID, `monitor_create {"delaySeconds":300,"prompt":"check later"}`)
	var info bgInfo
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &info); err != nil {
		t.Fatal(got, err)
	}
	var cwd string
	if err := sessionDB(t, d).QueryRowContext(t.Context(), "SELECT target_cwd FROM monitors WHERE id=?", strings.TrimPrefix(info.ID, "schedule-")).Scan(&cwd); err != nil || cwd != dir {
		t.Fatal(got, cwd, err)
	}
}
