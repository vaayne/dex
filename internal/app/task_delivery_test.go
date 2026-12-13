package app_test

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func TestUserStartsIndependentTaskSessions(t *testing.T) {
	t.Parallel()
	// Given a Bot with a busy Main Session and an unstarted Task.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "bash")
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	gate := t.TempDir()
	d.send(t, main.ID, taskGate(t, gate, "main-busy"))
	t.Cleanup(func() { releaseResultGate(t, gate, "main-busy") })
	waitTaskFile(t, filepath.Join(gate, "main-busy.pid"))
	d.setModel(t, "echo")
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
	eventually(t, "Task delivery finishes while Main is busy", func() (bool, any) {
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+first, nil, &detail)
		d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
		attention := detail.Task.AttentionReason != nil && *detail.Task.AttentionReason == "recovery_exhausted"
		return main.Busy && attention, fmt.Sprintf("Main busy=%t Task=%+v", main.Busy, detail.Task)
	})
}

func TestUserApprovesOneTaskProcessAndReceivesOneScopedDecision(t *testing.T) {
	t.Parallel()
	// Given a delivery Session and a local command that appends a harmless marker.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	putApprovalFixture(t, d)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Verify delivery", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sessionID := *task.ResponsibleSessionId
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	assertNoSecretApproval(t, conn, func(args map[string]any) string {
		return taskTurn(t, d, sessionID, "monitor_create "+taskJSON(t, args))
	})
	out := filepath.Join(t.TempDir(), "proof")
	command := `printf '%s\n' "$PWD" >> '` + out + `'`
	call := "monitor_create " + taskJSON(t, map[string]any{"type": "process", "command": command, "wake": "exit"})

	// When the Bot proposes the command, it waits for a complete, exact Owner approval.
	if answer := taskTurn(t, d, sessionID, call); !strings.Contains(answer, "asked the Owner") {
		t.Fatalf("want Task command approval, got %q", answer)
	}
	q := d.awaitQuestion(t, sessionID, "open")
	project := filepath.Join(dir, "agents", "default", "workspace")
	if !strings.Contains(q.Text, taskJSON(t, command)) || !strings.Contains(q.Text, project) || !strings.Contains(q.Text, task.Key) || count(t, conn, "SELECT count(*) FROM background_commands") != 0 {
		t.Fatalf("want full command in Task approval before any Process: %+v", q)
	}
	id := d.answer(t, sessionID, q.ID, "Allow monitor_create once", http.StatusAccepted)
	if answer := waitAnswer(t, d, id); !strings.Contains(answer, `"id":"command-`) {
		t.Fatalf("approved command did not start: %q", answer)
	}

	// Then the scoped terminal decision replaces the raw callback.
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
	if body, err := os.ReadFile(out); err != nil || strings.TrimSuffix(string(body), "\n") != project {
		t.Fatalf("exact command must run once: %q, %v", body, err)
	}
}

const approvalFixture = "synthetic-approval-\"quoted\"-fixture\\tail"

func putApprovalFixture(t *testing.T, d *dex) {
	t.Helper()
	d.must(t, http.MethodPut, "/api/bots/default/vault", map[string]string{
		"scope": "agent", "name": "APPROVAL_FIXTURE", "value": approvalFixture,
	}, nil)
}

func assertNoSecretApproval(t *testing.T, conn *sql.DB, call func(map[string]any) string) {
	t.Helper()
	for _, args := range []map[string]any{
		{"type": "process", "command": ": # " + approvalFixture, "wake": "none"},
		{"type": "process", "command": ":", "label": approvalFixture, "wake": "none"},
		{"type": "check", "command": ": # " + approvalFixture, "prompt": "fixture check", "delaySeconds": 60},
		{"type": "check", "command": ":", "prompt": approvalFixture, "delaySeconds": 60},
	} {
		answer := call(args)
		exposed := strings.Contains(answer, "asked the Owner") || strings.Contains(answer, approvalFixture)
		if !strings.Contains(answer, "known Vault value") || exposed {
			t.Fatal("the secret-bearing call did not receive a generic refusal")
		}
		for _, table := range []string{"questions", "outbox_messages", "background_commands", "monitors"} {
			if n := count(t, conn, "SELECT count(*) FROM "+table); n != 0 {
				t.Fatalf("a secret-bearing call created a record in %s", table)
			}
		}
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

func TestUserCannotUseContinueOrAutomationToBypassTaskScope(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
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
}

func TestUserStopsARunningTaskCheckAndResumesOnAFreshSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond})
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Stop an active check", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	id := *task.ResponsibleSessionId
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	project := filepath.Join(dir, "agents", "default", "workspace")
	// The check blocks on a FIFO after writing its PID, not before it starts.
	gate := filepath.Join(t.TempDir(), "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	fifo, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer fifo.Close()
	pidFile := filepath.Join(t.TempDir(), "check-pid")
	command := `printf '%s %s\n' "$$" "$PWD" > '` + pidFile + `'; read -r release < '` + gate + `'; printf escaped > '` + pidFile + `.escaped'; exit 10`
	start := func(session int64, command, prompt string) string {
		t.Helper()
		call := "monitor_create " + taskJSON(t, map[string]any{"type": "check", "command": command, "prompt": prompt, "delaySeconds": 60})
		if got := taskTurn(t, d, session, call); !strings.Contains(got, "asked the Owner") {
			t.Fatalf("check approval: %s", got)
		}
		q := d.awaitQuestion(t, session, "open")
		if !strings.Contains(q.Text, project) {
			t.Fatalf("approval omitted its effective project: %s", q.Text)
		}
		if got := waitAnswer(t, d, d.answer(t, session, q.ID, "Allow monitor_create once", http.StatusAccepted)); !strings.Contains(got, `"type":"check"`) {
			t.Fatalf("check did not register: %s", got)
		}
		var monitor string
		if err := conn.QueryRowContext(t.Context(), `SELECT id FROM monitors WHERE session_id=?`, session).Scan(&monitor); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET due_at=? WHERE id=?`, time.Now().UnixMilli(), monitor); err != nil {
			t.Fatal(err)
		}
		return monitor
	}
	old := start(id, command, "old check must be stopped")
	var pid int
	var cwd string
	if _, err := fmt.Sscan(waitTaskFile(t, pidFile), &pid, &cwd); err != nil || pid <= 0 || cwd != project {
		t.Fatalf("check ran in %q with PID %d: %v", cwd, pid, err)
	}
	path := "/api/tasks/" + task.Key
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "stop"}, nil)
	var resumed api.TaskSummary
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "resume"}, &resumed)
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId == id {
		t.Fatalf("resume reused old Session: %+v", resumed)
	}
	// Require cancellation before the check's own 20-second timeout.
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("old check still alive after Stop and Resume")
		}
	}
	const prompt = "Read the resumed check's unique proof"
	freshFile := filepath.Join(t.TempDir(), "fresh")
	fresh := start(*resumed.ResponsibleSessionId, `printf verified > '`+freshFile+`'; exit 10`, prompt)
	if got := waitTaskFile(t, freshFile); got != "verified" {
		t.Fatalf("new check result: %q", got)
	}
	if _, err := os.Stat(pidFile + ".escaped"); !os.IsNotExist(err) {
		t.Fatalf("old check escaped the cancellation: %v", err)
	}
	var oldState, outcome string
	if err := conn.QueryRowContext(t.Context(), `SELECT state, outcome FROM monitors WHERE id=?`, old).Scan(&oldState, &outcome); err != nil || oldState != "cancelled" || !strings.Contains(outcome, "unconfirmed") {
		t.Fatalf("old cancellation status: %s %s %v", oldState, outcome, err)
	}
	eventually(t, "one scoped terminal check carrying the original prompt", func() (bool, any) {
		var scoped, raw int
		err := conn.QueryRowContext(t.Context(), `SELECT
		 count(*) FILTER (WHERE kind='task_wake' AND instr(content, ?)>0 AND instr(content, ?)>0),
		 count(*) FILTER (WHERE kind='wake') FROM submissions WHERE session_id=?`, prompt, "monitor:"+fresh, *resumed.ResponsibleSessionId).Scan(&scoped, &raw)
		return err == nil && scoped == 1 && raw == 0, fmt.Sprintf("scoped=%d raw=%d err=%v", scoped, raw, err)
	})
}

func TestUserTaskSilentProcessReconcilesWithoutACompletionWake(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Silent check", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	id := *task.ResponsibleSessionId
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	command := taskGate(t, dir, "silent-task-process")
	call := "monitor_create " + taskJSON(t, map[string]any{"type": "process", "command": command, "wake": "none"})
	if got := taskTurn(t, d, id, call); !strings.Contains(got, "asked the Owner") {
		t.Fatalf("process approval: %s", got)
	}
	q := d.awaitQuestion(t, id, "open")
	if got := waitAnswer(t, d, d.answer(t, id, q.ID, "Allow monitor_create once", http.StatusAccepted)); !strings.Contains(got, `"id":"command-`) {
		t.Fatalf("process start: %s", got)
	}
	waitTaskFile(t, filepath.Join(dir, "silent-task-process.output"))
	if err := os.WriteFile(filepath.Join(dir, "silent-task-process.gate"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "silent completion reconciles without duplicates", func() (bool, any) {
		var exited, forbidden, recovery int
		var attention string
		err := conn.QueryRowContext(t.Context(), `SELECT attention_reason,
		(SELECT count(*) FROM background_commands WHERE session_id=? AND state='exited'),
		(SELECT count(*) FROM submissions WHERE session_id=? AND (kind='wake' OR instr(content, 'process_ended')>0)),
		(SELECT count(*) FROM submissions WHERE session_id=? AND id LIKE 'task-recovery:%')
		FROM tasks WHERE id=?`, id, id, id, task.Id).Scan(&attention, &exited, &forbidden, &recovery)
		return err == nil && exited == 1 && forbidden == 0 && recovery == 1 && attention == "recovery_exhausted", fmt.Sprintf("exited=%d wakes=%d recovery=%d attention=%s err=%v", exited, forbidden, recovery, attention, err)
	})
}

func TestUserTaskReminderDeliversItsPromptAsScopedData(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond})
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Remember the fixture", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	id := *task.ResponsibleSessionId
	conn := controlWriteDB(t, dir)
	waitQuiet(t, conn)
	const prompt = "Recall the unique synthetic meeting agenda"
	var reminder api.Monitor
	taskToolJSON(t, d, id, "monitor_create", map[string]any{"type": "reminder", "prompt": prompt, "delaySeconds": 60}, &reminder)
	if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET due_at=? WHERE id=?`, time.Now().UnixMilli(), strings.TrimPrefix(reminder.Id, "schedule-")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "one reminder decision with prompt and no raw wake", func() (bool, any) {
		var notice, raw int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE kind='task_wake' AND instr(content, 'monitor_ended')>0 AND instr(content, ?)>0), count(*) FILTER (WHERE kind='wake') FROM submissions WHERE session_id=?`, prompt, id).Scan(&notice, &raw)
		return err == nil && notice == 1 && raw == 0, fmt.Sprintf("scoped=%d raw=%d err=%v", notice, raw, err)
	})
}
