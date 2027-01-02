package app_test

import (
	"encoding/json/v2"
	"fmt"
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

func TestTaskWorkdirBlockedByPendingChildWebInputDuringInReview(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	q := sqlc.New(conn)

	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	requests := registerCLITestAPI(t, d, release)
	d.setModel(t, "tool")

	dir1, dir2 := t.TempDir(), t.TempDir()
	otherDir1, otherDir2 := t.TempDir(), t.TempDir()

	var task, other api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]any{
		"assigneeBotId": "default", "title": "In-review child guard", "status": "in_progress",
		"workdir": api.Workdir{RunnerID: "local", Path: dir1},
	}, &task, 201)
	d.must(t, "POST", "/api/tasks", map[string]any{
		"assigneeBotId": "default", "title": "Unrelated task", "status": "ready",
		"workdir": api.Workdir{RunnerID: "local", Path: otherDir1},
	}, &other, 201)
	waitQuiet(t, conn)
	deliveryID := *task.ResponsibleSessionId

	// Spawn a Child inheriting Task workdir (workdir_explicit = 0) and let it finish its first turn.
	spawnArgs := taskJSON(t, map[string]string{
		"title": "Inherited child", "message": "initial work", "provider": "faux", "modelId": "echo",
	})
	spawnTurn := uuid.NewV7().String()
	d.must(t, "POST", sessionPath(deliveryID, "messages"), map[string]string{
		"id": spawnTurn, "text": "session_new " + spawnArgs,
	}, nil, 202)
	var child childRef
	spawnAnswer := waitAnswer(t, d, spawnTurn)
	raw, ok := strings.CutPrefix(spawnAnswer, "tool: ")
	if !ok || json.Unmarshal([]byte(raw), &child) != nil || child.ID == "" {
		t.Fatalf("session_new failed: %s", spawnAnswer)
	}
	childID := child.conversation(t)
	waitQuiet(t, conn)
	childRow, err := q.GetSession(t.Context(), childID)
	if err != nil || childRow.Cwd != dir1 || childRow.WorkdirExplicit != 0 {
		t.Fatalf("child did not inherit Task workdir: %+v %v", childRow, err)
	}

	// Submit Task to in_review from its responsible delivery Session.
	reviewArgs := taskJSON(t, map[string]string{
		"id": task.Key, "status": "in_review", "result": "ready for review",
	})
	reviewTurn := uuid.NewV7().String()
	d.must(t, "POST", sessionPath(deliveryID, "messages"), map[string]string{
		"id": reviewTurn, "text": "task_update " + reviewArgs,
	}, nil, 202)
	waitAnswer(t, d, reviewTurn)
	waitQuiet(t, conn)
	var detail api.TaskDetail
	d.must(t, "GET", "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Status != api.TaskStatusInReview {
		t.Fatalf("task status = %s, want in_review", detail.Task.Status)
	}

	// Send a direct Web message to the inherited Child while the Task is in_review and hold it pending/executing.
	d.must(t, "PUT", fmt.Sprintf("/api/bots/default/sessions/%d/settings", childID), map[string]string{
		"provider": "cli-test-api", "modelId": "test-api",
	}, nil)
	webTurn := d.send(t, childID, "direct web follow-up during in_review")
	<-requests // Child turn is now actively executing in dir1.

	// Changing Task workdir while the Child's direct Web input is pending must be rejected with 409.
	d.must(t, "PATCH", "/api/tasks/"+task.Key, map[string]any{
		"workdir": api.Workdir{RunnerID: "local", Path: dir2},
	}, nil, 409)
	d.must(t, "GET", "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Workdir == nil || detail.Task.Workdir.Path != dir1 {
		t.Fatalf("task workdir changed while child was pending: %+v", detail.Task.Workdir)
	}

	// Unrelated Task must still be editable without interference.
	var otherUpdated api.TaskSummary
	d.must(t, "PATCH", "/api/tasks/"+other.Key, map[string]any{
		"workdir": api.Workdir{RunnerID: "local", Path: otherDir2},
	}, &otherUpdated)
	if otherUpdated.Workdir == nil || otherUpdated.Workdir.Path != otherDir2 {
		t.Fatalf("unrelated task workdir = %+v, want %q", otherUpdated.Workdir, otherDir2)
	}

	// Once the Child's direct Web input completes, changing Task workdir succeeds.
	close(release)
	if state := waitSettled(t, conn, webTurn); !strings.HasPrefix(state, "done/") {
		t.Fatalf("child web turn state = %s, want done/*", state)
	}
	var updated api.TaskSummary
	d.must(t, "PATCH", "/api/tasks/"+task.Key, map[string]any{
		"workdir": api.Workdir{RunnerID: "local", Path: dir2},
	}, &updated)
	if updated.Workdir == nil || updated.Workdir.Path != dir2 {
		t.Fatalf("task workdir after child settled = %+v, want %q", updated.Workdir, dir2)
	}
	respRow, err := q.GetSession(t.Context(), deliveryID)
	if err != nil || respRow.Cwd != dir2 {
		t.Fatalf("responsible session cwd = %q, want %q (%v)", respRow.Cwd, dir2, err)
	}
}
