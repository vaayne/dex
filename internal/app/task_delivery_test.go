package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
)

func TestUserStartsIndependentTaskSessions(t *testing.T) {
	t.Parallel()
	// Given a Bot with a Main Session and an unstarted Task.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	create := func(title, status string) string {
		t.Helper()
		var task api.TaskSummary
		d.must(t, http.MethodPost, "/api/tasks", map[string]string{
			"title": title, "assigneeBotId": "default", "status": status,
		}, &task, http.StatusCreated)
		return task.Key
	}
	backlog := create("Later", "backlog")

	// When the Owner starts two Tasks on the same Bot.
	first := create("First delivery", "in_progress")
	second := create("Second delivery", "in_progress")

	// Then each Task has a separate responsible Session, and Backlog does not start.
	responsible := func(key string) int64 {
		t.Helper()
		var detail struct {
			Task struct {
				ResponsibleSessionID int64 `json:"responsibleSessionId"`
			} `json:"task"`
		}
		d.must(t, http.MethodGet, "/api/tasks/"+key, nil, &detail)
		return detail.Task.ResponsibleSessionID
	}
	a, b := responsible(first), responsible(second)
	if a == 0 || b == 0 || a == b || a == main.ID || b == main.ID {
		t.Fatalf("want two distinct responsible Sessions outside Main; got %d and %d with Main %d", a, b, main.ID)
	}
	if id := responsible(backlog); id != 0 {
		t.Fatalf("Backlog started Session %d", id)
	}
}

func TestUserApprovesOneTaskProcessAndReceivesOneScopedDecision(t *testing.T) {
	t.Parallel()
	// Given a delivery Session and a local command that appends a harmless marker.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Verify delivery", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sessionID := *task.ResponsibleSessionId
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	out := filepath.Join(t.TempDir(), "proof")
	command := "printf verified >> '" + out + "'"
	call := "monitor_create " + taskJSON(t, map[string]any{"type": "process", "command": command, "wake": "none"})

	// When the Bot proposes the command, it waits for a complete, exact Owner approval.
	if answer := taskTurn(t, d, sessionID, call); !strings.Contains(answer, "asked the Owner") {
		t.Fatalf("want Task command approval, got %q", answer)
	}
	q := d.awaitQuestion(t, sessionID, "open")
	if !strings.Contains(q.Text, command) || !strings.Contains(q.Text, task.Key) || count(t, conn, "SELECT count(*) FROM background_commands") != 0 {
		t.Fatalf("want full command in Task approval before any Process: %+v", q)
	}
	id := d.answer(t, sessionID, q.ID, "Allow monitor_create once", http.StatusAccepted)
	if answer := waitAnswer(t, d, id); !strings.Contains(answer, `"id":"command-`) {
		t.Fatalf("approved command did not start: %q", answer)
	}

	// Then the scoped terminal decision replaces the raw callback, even for wake:none.
	eventually(t, "one Process decision in the delivery Session", func() (bool, any) {
		var decisions, raw int
		err := conn.QueryRowContext(t.Context(), `SELECT
		count(*) FILTER (WHERE kind = 'task_wake' AND instr(content, 'process_ended') > 0),
		count(*) FILTER (WHERE kind = 'wake') FROM submissions WHERE session_id = ?`, sessionID).Scan(&decisions, &raw)
		return err == nil && decisions == 1 && raw == 0, fmt.Sprintf("decisions=%d raw=%d err=%v", decisions, raw, err)
	})
	waitQuiet(t, conn)
	if answer := taskTurn(t, d, sessionID, call); !strings.Contains(answer, "already claimed") {
		t.Fatalf("a different key must not replay the same effect: %q", answer)
	}
	if body, err := os.ReadFile(out); err != nil || string(body) != "verified" {
		t.Fatalf("exact command must run once: %q, %v", body, err)
	}
}

func TestUserStopsAndResumesOnlyTheCurrentTaskDelivery(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	create := func(name string) api.TaskSummary {
		t.Helper()
		var task api.TaskSummary
		d.must(t, http.MethodPost, "/api/tasks", map[string]string{
			"title": name, "status": "in_progress", "assigneeBotId": "default",
		}, &task, http.StatusCreated)
		return task
	}
	a, b := create("Pause this delivery"), create("Do not touch this delivery")
	oldID, otherID := *a.ResponsibleSessionId, *b.ResponsibleSessionId
	path := "/api/tasks/" + a.Key
	var stopped, resumed api.TaskSummary
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "stop"}, &stopped)
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "resume"}, &resumed)
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId == oldID {
		t.Fatalf("resume must allocate a new Session: %+v", resumed)
	}
	message := func(sessionID int64, taskKey string) int {
		t.Helper()
		return d.request(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", sessionID),
			taskJSON(t, map[string]string{"id": uuid.NewV7().String(), "text": "Owner follow-up", "taskId": taskKey}),
			map[string]string{"Content-Type": "application/json"}).StatusCode
	}
	for _, tc := range []struct {
		id   int64
		key  string
		want bool
	}{
		{oldID, a.Key, false}, {*resumed.ResponsibleSessionId, b.Key, false},
		{*resumed.ResponsibleSessionId, a.Key, true}, {otherID, b.Key, true},
	} {
		if code := message(tc.id, tc.key); (code == http.StatusAccepted) != tc.want {
			t.Errorf("message %d/%s => %d, accepted wanted=%t", tc.id, tc.key, code, tc.want)
		}
	}
}

func TestUserCannotUseContinueAutomationOrACPToBypassTaskScope(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	registerAcpProvider(t, d)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Keep this delivery scoped", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	chat := *task.ResponsibleSessionId
	conn := sessionDB(t, d)
	waitQuiet(t, conn)

	for _, tc := range []struct {
		path string
		body any
	}{
		{sessionPath(chat, "continue"), map[string]string{"id": uuid.NewV7().String()}},
		{routinesPath, boundRoutine(chat, "A schedule may not inherit delivery scope")},
	} {
		resp := d.request(t, http.MethodPost, tc.path, taskJSON(t, tc.body), map[string]string{"Content-Type": "application/json"})
		if resp.StatusCode < 400 {
			t.Fatalf("unexpected bypass through %s: %d", tc.path, resp.StatusCode)
		}
	}
	project := t.TempDir()
	d.must(t, http.MethodPut, sessionPath(chat, "project"), map[string]string{"cwd": project}, nil)
	cfg := d.request(t, http.MethodPut, sessionPath(chat, "settings"), taskJSON(t, map[string]string{
		"provider": acpProviderID, "modelId": "default",
	}), map[string]string{"Content-Type": "application/json"})
	if cfg.StatusCode < 400 {
		id := uuid.NewV7().String()
		msg := d.request(t, http.MethodPost, sessionPath(chat, "messages"), taskJSON(t, map[string]string{
			"id": id, "text": "This Task must not launch an ACP CLI",
		}), map[string]string{"Content-Type": "application/json"})
		if msg.StatusCode == http.StatusAccepted {
			if state := waitSettled(t, conn, id); !strings.HasPrefix(state, "unanswered/") {
				t.Fatalf("uncontainable Task execution was not blocked: %s", state)
			}
		} else if msg.StatusCode != http.StatusBadRequest && msg.StatusCode != http.StatusForbidden {
			t.Fatalf("unexpected scope response: %d", msg.StatusCode)
		}
	}
	if got := readAcpInputs(t, project); len(got) != 0 {
		t.Fatalf("Task caused a prompt on an ACP CLI: %+v", got)
	}
}
