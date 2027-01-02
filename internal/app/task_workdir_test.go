package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestTaskWorkdirLifecycle(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	q := sqlc.New(conn)
	first := api.Workdir{RunnerID: "local", Path: t.TempDir()}
	next := api.Workdir{RunnerID: "local", Path: t.TempDir()}
	var task api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]any{"title": "Test pinned directory", "assigneeBotId": "default", "workdir": first}, &task, 201)
	if task.Workdir == nil || *task.Workdir != first {
		t.Fatal("missing initial environment")
	}
	path := "/api/tasks/" + task.Key
	machine, _ := pairTaskRunner(t, d)
	d.must(t, "PATCH", path, map[string]any{"workdir": api.Workdir{RunnerID: machine}}, nil, 400)
	file := filepath.Join(first.Path, "file")
	writeFile(t, file, "test")
	for _, invalid := range []string{"relative", file, filepath.Join(first.Path, "missing")} {
		d.must(t, "PATCH", path, map[string]any{"workdir": api.Workdir{RunnerID: "local", Path: invalid}}, nil, 400)
	}
	for _, field := range []string{"status", "deliveryAction", "assigneeBotId"} {
		d.must(t, "PATCH", path, map[string]any{"workdir": next, field: map[string]string{"status": "in_progress", "deliveryAction": "stop", "assigneeBotId": "default"}[field]}, nil, 400)
	}
	d.must(t, "PATCH", path, map[string]string{"status": "in_progress"}, &task)
	waitQuiet(t, conn)
	id := *task.ResponsibleSessionId
	check := func(w api.Workdir) {
		t.Helper()
		row, err := q.GetSession(t.Context(), id)
		if err != nil || row.RunnerID != w.RunnerID || row.Cwd != w.Path || task.Workdir == nil || *task.Workdir != w {
			t.Fatalf("session %d environment %s %s, task %+v, want %+v (%v)", id, row.RunnerID, row.Cwd, task.Workdir, w, err)
		}
	}
	check(first)
	d.must(t, "PATCH", path, map[string]any{"workdir": next}, &task)
	check(next)
	d.must(t, "PATCH", path, map[string]string{"deliveryAction": "stop"}, nil)
	d.must(t, "PATCH", path, map[string]any{"workdir": api.Workdir{}}, nil, 409)
	d.must(t, "PATCH", path, map[string]string{"status": "in_progress"}, &task)
	if *task.ResponsibleSessionId != id {
		t.Fatal("lost original session")
	}
	waitQuiet(t, conn)
	check(next)
}

func TestDeletedWorkdirSubmitAndContinue(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	d.setModel(t, "spawn")
	id := d.newSession(t).ID
	dir := t.TempDir()
	d.must(t, "PUT", workdirURL(id), map[string]string{"cwd": dir}, nil)
	waitSettled(t, conn, d.send(t, id, "not json"))
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	d.setModel(t, "echo")
	request := uuid.NewV7().String()
	d.must(t, "POST", continuePath(id), map[string]string{"id": request}, nil, 400)
	message := uuid.NewV7().String()
	d.must(t, "POST", sessionPath(id, "messages"), map[string]string{"id": message, "text": "new message"}, nil, 400)
	for _, receipt := range []string{request, message} {
		if state := waitSettled(t, conn, receipt); !strings.HasPrefix(state, "unanswered/") || !strings.Contains(state, "directory") {
			t.Fatalf("receipt: %s", state)
		}
	}
}

func TestTaskWorkdirSurvivesProjectChangeAndRestart(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	d := startDex(t, data, "")
	d.setModel(t, "echo")
	first := api.Workdir{RunnerID: "local", Path: t.TempDir()}
	next := api.Workdir{RunnerID: "local", Path: t.TempDir()}
	var project struct {
		ID string `json:"id"`
	}
	d.must(t, "POST", "/api/projects", map[string]any{"name": "Delivery", "workdir": first}, &project, 201)
	create := func(title string, w api.Workdir) api.TaskSummary {
		t.Helper()
		var task api.TaskSummary
		d.must(t, "POST", "/api/tasks", map[string]string{"projectId": project.ID, "assigneeBotId": "default", "title": title, "status": "in_progress"}, &task, 201)
		if task.Workdir == nil || *task.Workdir != w {
			t.Fatalf("%s workdir %+v, want %+v", title, task.Workdir, w)
		}
		return task
	}
	old := create("First", first)
	waitQuiet(t, sessionDB(t, d))
	path := "/api/tasks/" + old.Key
	d.must(t, "PATCH", path, map[string]string{"deliveryAction": "stop"}, nil)
	d.must(t, "PATCH", "/api/projects/"+project.ID, map[string]any{"workdir": next}, nil)
	d.stop()
	d = startDex(t, data, "")
	create("Second", next)
	var restarted api.TaskSummary
	d.must(t, "PATCH", path, map[string]string{"status": "in_progress"}, &restarted)
	if restarted.Workdir == nil || *restarted.Workdir != first || *restarted.ResponsibleSessionId != *old.ResponsibleSessionId {
		t.Fatalf("restart lost Task environment: %+v", restarted)
	}
	waitQuiet(t, sessionDB(t, d))
}

func TestTwoProjectsShareCoderAndParallelTasksKeepPinnedWorkdir(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	q := sqlc.New(conn)

	// One shared Coder Bot (from built-in template) + second Bot for reassignment.
	var coder, reviewer struct {
		ID string `json:"id"`
	}
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Coder", "templateId": "coder"}, &coder, 201)
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Reviewer"}, &reviewer, 201)

	projADir, projBDir := t.TempDir(), t.TempDir()
	wt1, wt2 := t.TempDir(), t.TempDir()
	var projA, projB struct {
		ID string `json:"id"`
	}
	d.must(t, "POST", "/api/projects", map[string]any{"name": "ProjectA", "workdir": api.Workdir{RunnerID: "local", Path: projADir}}, &projA, 201)
	d.must(t, "POST", "/api/projects", map[string]any{"name": "ProjectB", "workdir": api.Workdir{RunnerID: "local", Path: projBDir}}, &projB, 201)

	// Two parallel Tasks in ProjectA pinned to separate worktrees, plus one Task in ProjectB on the same Coder Bot,
	// plus one non-code Task with no directory (empty path on local).
	var tA1, tA2, tB, tNonCode api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]any{"projectId": projA.ID, "assigneeBotId": coder.ID, "title": "Parallel A1", "status": "in_progress", "workdir": api.Workdir{RunnerID: "local", Path: wt1}}, &tA1, 201)
	d.must(t, "POST", "/api/tasks", map[string]any{"projectId": projA.ID, "assigneeBotId": coder.ID, "title": "Parallel A2", "status": "in_progress", "workdir": api.Workdir{RunnerID: "local", Path: wt2}}, &tA2, 201)
	d.must(t, "POST", "/api/tasks", map[string]any{"projectId": projB.ID, "assigneeBotId": coder.ID, "title": "Project B Task", "status": "in_progress"}, &tB, 201)
	d.must(t, "POST", "/api/tasks", map[string]any{"assigneeBotId": coder.ID, "title": "Non-code Task", "status": "in_progress"}, &tNonCode, 201)
	waitQuiet(t, conn)

	assertSessionDir := func(name string, sessionID int64, wantRunner, wantPath string) {
		t.Helper()
		row, err := q.GetSession(t.Context(), sessionID)
		if err != nil || row.RunnerID != wantRunner || row.Cwd != wantPath {
			t.Fatalf("%s session %d = (%q, %q), want (%q, %q), err=%v", name, sessionID, row.RunnerID, row.Cwd, wantRunner, wantPath, err)
		}
	}
	assertSessionDir("A1", *tA1.ResponsibleSessionId, "local", wt1)
	assertSessionDir("A2", *tA2.ResponsibleSessionId, "local", wt2)
	assertSessionDir("B", *tB.ResponsibleSessionId, "local", projBDir)
	assertSessionDir("NonCode", *tNonCode.ResponsibleSessionId, "local", "")
	if tNonCode.Workdir == nil || tNonCode.Workdir.RunnerID != "local" || tNonCode.Workdir.Path != "" {
		t.Fatalf("non-code task workdir = %+v", tNonCode.Workdir)
	}

	// Reassigning A1 to Reviewer preserves A1's pinned worktree (wt1) on the new Assignee's delivery Session.
	var reassigned api.TaskSummary
	d.must(t, "PATCH", "/api/tasks/"+tA1.Key, map[string]string{"assigneeBotId": reviewer.ID}, &reassigned)
	waitQuiet(t, conn)
	if reassigned.Workdir == nil || reassigned.Workdir.RunnerID != "local" || reassigned.Workdir.Path != wt1 {
		t.Fatalf("reassigned task workdir = %+v, want %q", reassigned.Workdir, wt1)
	}
	assertSessionDir("A1 reassigned", *reassigned.ResponsibleSessionId, "local", wt1)
}
