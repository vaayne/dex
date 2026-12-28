package app_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Use the paired Machine fixture as the workspace transport so these tests
// exercise session authorization without provisioning a real container.
func seedTaskWorkspace(t *testing.T, d *dex, workspace *machine, delivery int64, cwd string) (api.TaskSummary, *sql.DB) {
	t.Helper()
	host := addMachine(t, d, "Workspace Docker host")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Workspace access", "assigneeBotId": "default", "status": "ready",
	}, &task, http.StatusCreated)
	conn := sessionDB(t, d)
	writeTaskRunnerFixture(t, conn, "INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES (?, '', '')", host.envID)
	writeTaskRunnerFixture(t, conn, "INSERT INTO docker_runners (runner_id, host_id, marker, phase) VALUES (?, ?, 'workspace', 'ready')", workspace.envID, host.envID)
	writeTaskRunnerFixture(t, conn, "INSERT INTO task_docker_provisions (task_id, mode, runner_id, workdir) VALUES (?, 'create_docker', ?, ?)", task.Id, workspace.envID, cwd)
	writeTaskRunnerFixture(t, conn, "UPDATE tasks SET status = 'in_progress', generation = 1, responsible_session_id = ? WHERE id = ?", delivery, task.Id)
	writeTaskRunnerFixture(t, conn, "UPDATE sessions SET runner_id = ?, cwd = ? WHERE id = ?", workspace.envID, cwd, delivery)
	writeTaskRunnerFixture(t, conn, "INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES (?, 1, ?, 'default')", task.Id, delivery)
	return task, conn
}

func writeTaskRunnerFixture(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestTaskRunnerSessionUpdateRequiresCallerAndTargetGrant(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	workspace := enrollMachine(t, d)
	workspace.connect(d)
	root := filepath.Join(workspace.state, "workspace")
	project := filepath.Join(root, "subdir")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	delivery := d.newSession(t).ID
	task, conn := seedTaskWorkspace(t, d, workspace, delivery, root)
	var main, reviewer api.Session
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Reviewer"}, &bot, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/bots/"+bot.ID+"/sessions", map[string]string{"title": "Review"}, &reviewer, http.StatusCreated)
	reviewPath := fmt.Sprintf("/api/bots/%s/sessions/%d", bot.ID, reviewer.Id)
	d.must(t, http.MethodPut, reviewPath+"/settings", map[string]string{"provider": "faux", "modelId": "tool"}, nil)
	writeTaskRunnerFixture(t, conn, "INSERT INTO task_runner_collaborators (task_id, bot_id, created_at) VALUES (?, ?, 0)", task.Id, bot.ID)
	writeTaskRunnerFixture(t, conn, "UPDATE sessions SET runner_id = ?, cwd = ? WHERE id = ?", workspace.envID, root, reviewer.Id)
	writeTaskRunnerFixture(t, conn, "INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES (?, 1, ?, ?)", task.Id, reviewer.Id, bot.ID)

	updateProject := func(botID string, caller, target int64, cwd, want string) {
		t.Helper()
		request := uuid.NewV7().String()
		text := fmt.Sprintf(`session_update {"session":%q,"cwd":%q}`, fmt.Sprint(target), cwd)
		path := fmt.Sprintf("/api/bots/%s/sessions/%d/messages", botID, caller)
		d.must(t, http.MethodPost, path, map[string]string{"id": request, "text": text}, nil, http.StatusAccepted)
		if receipt := waitResultSubmission(t, conn, request, "done"); !strings.Contains(receipt.answer, want) {
			t.Fatalf("caller %d updating Session %d: %s, want %q", caller, target, receipt.answer, want)
		}
	}
	// A Task manager without a workspace grant cannot distinguish an existing
	// path from a missing one, or change the Delivery Session's directory.
	for _, path := range []string{project, filepath.Join(root, "missing")} {
		updateProject("default", main.Id, delivery, path, "runner access denied")
	}
	q := sqlc.New(conn)
	if saved, err := q.GetSession(t.Context(), delivery); err != nil || saved.Cwd != root {
		t.Fatalf("Delivery Session project after denied calls: %q, %v", saved.Cwd, err)
	}

	updateProject("default", delivery, delivery, project, "Changes apply to inputs")
	updateProject(bot.ID, reviewer.Id, reviewer.Id, project, "Changes apply to inputs")
	for _, id := range []int64{delivery, reviewer.Id} {
		if saved, err := q.GetSession(t.Context(), id); err != nil || saved.Cwd != project {
			t.Fatalf("Session %d project after authorized update: %q, %v", id, saved.Cwd, err)
		}
	}
}
