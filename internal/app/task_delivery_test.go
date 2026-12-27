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

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner/runnertest"
	"github.com/vaayne/dex/internal/session"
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
	ready := create("Later", "ready")

	// When the Owner starts two Tasks on the same Bot.
	first := create("First delivery", "in_progress")
	second := create("Second delivery", "in_progress")

	// Then each Task has a separate responsible Session, and Ready does not start.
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
	if id := responsible(ready); id != 0 {
		t.Fatalf("Ready started Session %d", id)
	}
	eventually(t, "Task delivery finishes while Main is busy", func() (bool, any) {
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+first, nil, &detail)
		d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
		attention := detail.Task.AttentionReason != nil && *detail.Task.AttentionReason == "stopped"
		return main.Busy && attention, fmt.Sprintf("Main busy=%t Task=%+v", main.Busy, detail.Task)
	})
}

func TestUserTaskWithoutModelNeedsAttention(t *testing.T) {
	t.Parallel()
	// Given a new Bot with no model and a model override only on Main.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	main := d.mainSession(t)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/settings", main),
		map[string]string{"provider": "faux", "modelId": "echo"}, nil)

	// When the Owner starts a new Task.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Delivery without a model", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	if task.ResponsibleSessionId == nil {
		t.Fatal("Task has no delivery Session")
	}

	// Then the delivery stops, and the Owner can see the same reason in the Timeline and Main.
	const reason = "the bot has no model; choose one in Settings"
	conn := taskResultDB(t, dir)
	eventually(t, "Task delivery to settle as needs_attention with a model error in the Timeline", func() (bool, any) {
		var status string
		err := conn.QueryRowContext(t.Context(), `SELECT status FROM submissions WHERE session_id = ? AND source = 'task'`,
			*task.ResponsibleSessionId).Scan(&status)
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
		explicit := false
		for _, entry := range detail.Entries {
			if entry.ActorKind == "system" && strings.Contains(entry.Content, reason) {
				explicit = true
			}
		}
		state := ""
		if detail.Task.WorkState != nil {
			state = string(*detail.Task.WorkState)
		}
		return err == nil && status == "unanswered" && state == "needs_attention" && explicit,
			fmt.Sprintf("delivery=%q workState=%q explicitTimeline=%t err=%v", status, state, explicit, err)
	})
	d.watch(t, main).until(t, "Main receives the missing model reason", answeredWith(reason))
}

func TestUserTaskProcessRunsUnattendedAndReturnsOneScopedDecision(t *testing.T) {
	t.Parallel()
	// Given a delivery Session and a local command that appends a harmless marker.
	dir := t.TempDir()
	d := startDex(t, dir, "")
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
	command := `printf '%s\n' "$PWD" >> '` + out + `'`
	call := "monitor_create " + taskJSON(t, map[string]any{"command": command, "wake": "exit"})

	// When the Bot starts the command, it runs under the Bot's normal tool policy.
	if answer := taskTurn(t, d, sessionID, call); !strings.Contains(answer, `"id":"command-`) {
		t.Fatalf("command did not start without the Owner: %q", answer)
	}

	// Then the scoped terminal decision replaces the raw callback.
	eventually(t, "one Process decision in the delivery Session", func() (bool, any) {
		var decisions, raw int
		err := conn.QueryRowContext(t.Context(), `SELECT
		count(*) FILTER (WHERE source = 'task' AND instr(content, 'process_ended') > 0),
		count(*) FILTER (WHERE source = 'wake') FROM submissions WHERE session_id = ?`, sessionID).Scan(&decisions, &raw)
		return err == nil && decisions == 1 && raw == 0, fmt.Sprintf("decisions=%d raw=%d err=%v", decisions, raw, err)
	})
	project := filepath.Join(dir, "agents", "default", "workspace")
	if body, err := os.ReadFile(out); err != nil || strings.TrimSuffix(string(body), "\n") != project {
		t.Fatalf("command must run once in the Session project: %q, %v", body, err)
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
	if stopped.Status != api.TaskStatusReady || stopped.ResponsibleSessionId != nil {
		t.Fatalf("stop must return Task to ready without responsible Session: %+v", stopped)
	}
	d.must(t, http.MethodPatch, path, map[string]string{"status": "in_progress"}, &resumed)
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId != oldID {
		t.Fatalf("restart must reuse Session %d: %+v", oldID, resumed)
	}
	var otherDetail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+b.Key, nil, &otherDetail)
	if otherDetail.Task.ResponsibleSessionId == nil || *otherDetail.Task.ResponsibleSessionId != otherID {
		t.Fatalf("stopping and restarting A must not disturb B: %+v", otherDetail.Task)
	}
}

func TestUserRestartsTaskInTheSameNativeSession(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	q := sqlc.New(conn)
	ctx := t.Context()
	d.setModel(t, "echo")

	// Given a Task with conversation history, a running user turn, and a queued user turn.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Keep the delivery conversation", "status": "in_progress", "assigneeBotId": "default",
	}, &task, http.StatusCreated)
	id := *task.ResponsibleSessionId
	waitQuiet(t, conn)
	const history = "remember this delivery detail"
	if answer := taskTurn(t, d, id, history); !strings.Contains(answer, history) {
		t.Fatalf("initial chat: %q", answer)
	}
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{
		"provider": "faux", "modelId": "bash", "thinkingLevel": "off",
	}, nil)
	gate := t.TempDir()
	project := t.TempDir()
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/project", id), map[string]string{"cwd": project}, nil)
	active := d.send(t, id, taskGate(t, gate, "old-turn"))
	waitTaskFile(t, filepath.Join(gate, "old-turn.pid"))
	marker := filepath.Join(gate, "queued-ran")
	queued := d.send(t, id, "printf escaped > '"+marker+"'")
	if sub, err := q.GetSubmission(ctx, queued); err != nil || sub.Status != "pending" || sub.AdmittedAt.Valid {
		t.Fatalf("expected a queued user receipt, got %+v, %v", sub, err)
	}
	before, err := q.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if before.Cwd != project {
		t.Fatalf("project was not saved before Stop: %q, want %q", before.Cwd, project)
	}
	path := "/api/tasks/" + task.Key
	var beforeDetail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &beforeDetail)
	if len(beforeDetail.Sessions) != 1 || beforeDetail.Sessions[0].SessionId != id {
		t.Fatalf("initial Session links = %+v", beforeDetail.Sessions)
	}
	linkedAt := beforeDetail.Sessions[0].LinkedAt

	// When the Owner stops delivery, changes the model, and chats before explicitly starting again.
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "stop"}, nil)
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{
		"provider": "faux", "modelId": "think", "thinkingLevel": "high",
	}, nil)
	const readyChat = "ordinary ready chat"
	if answer := taskTurn(t, d, id, readyChat); !strings.Contains(answer, "think high: "+readyChat) {
		t.Fatalf("ready chat did not use the changed model: %q", answer)
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Status != api.TaskStatusReady || detail.Task.ResponsibleSessionId != nil {
		t.Fatalf("ordinary chat changed Task: %+v", detail.Task)
	}
	var resumed api.TaskSummary
	d.must(t, http.MethodPatch, path, map[string]string{"status": "in_progress"}, &resumed)

	// Then the assigned turn settles in the original conversation under a new generation.
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId != id {
		t.Fatalf("explicit Start must reuse Session %d, got %v", id, resumed.ResponsibleSessionId)
	}
	waitOneCurrentAssignedWake(t, conn, task.Id, id)
	after, err := q.GetSession(ctx, id)
	if err != nil || after.ExecutionID != before.ExecutionID || after.ModelProvider != "faux" || after.ModelID != "think" || after.ThinkingLevel != "high" || after.Cwd != before.Cwd || after.RunnerID != before.RunnerID {
		t.Fatalf("native conversation or settings changed: before=%+v after=%+v, %v", before, after, err)
	}
	for i, receipt := range []string{active, queued} {
		stopped, err := q.GetSubmission(ctx, receipt)
		if err != nil || stopped.Status != "unanswered" || !stopped.Reason.Valid || stopped.Reason.String != "stopped" || stopped.AdmittedAt.Valid != (i == 0) {
			t.Fatalf("old receipt %s: %+v, %v", receipt, stopped, err)
		}
		if err := session.CheckToolWrite(ctx, q, after, stopped); err == nil {
			t.Fatalf("old receipt %s can still write through tools", receipt)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old queued command ran or marker check failed: %v", err)
	}
	w := d.watch(t, id)
	w.until(t, "history and newer messages in the same conversation", func(tr *transcript) bool {
		var first, second bool
		for _, entry := range tr.items {
			if entry.Kind == "user" {
				first = first || entry.Text == history
				second = second || entry.Text == readyChat
			}
		}
		return first && second
	})
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Sessions) != 1 || detail.Sessions[0].SessionId != id || detail.Sessions[0].LinkedAt != linkedAt {
		t.Fatalf("restarting multiplied Session links: %+v", detail.Sessions)
	}

	// A second Stop and explicit Start keeps the same Session and native conversation.
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "stop"}, nil)
	d.must(t, http.MethodPatch, path, map[string]string{"status": "in_progress"}, &resumed)
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId != id {
		t.Fatalf("second Start must reuse Session %d, got %v", id, resumed.ResponsibleSessionId)
	}
	waitOneCurrentAssignedWake(t, conn, task.Id, id)
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Sessions) != 1 || detail.Sessions[0].SessionId != id || detail.Sessions[0].LinkedAt != linkedAt {
		t.Fatalf("second restart changed Session links: %+v", detail.Sessions)
	}
	if again, err := q.GetSession(ctx, id); err != nil || again.ExecutionID != before.ExecutionID {
		t.Fatalf("second restart changed native conversation: %+v, %v", again, err)
	}
}

func TestUserReopensDoneAndCancelledTasksIntoTheSameSession(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	q := sqlc.New(conn)
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Reopen delivery", "status": "in_progress", "assigneeBotId": "default",
	}, &task, http.StatusCreated)
	id := *task.ResponsibleSessionId
	waitQuiet(t, conn)
	path := "/api/tasks/" + task.Key
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Sessions) != 1 || detail.Sessions[0].SessionId != id {
		t.Fatalf("initial Session links = %+v", detail.Sessions)
	}
	linkedAt := detail.Sessions[0].LinkedAt

	restart := func(stage string) {
		t.Helper()
		assertTaskRestartReusesSession(t, d, conn, q, path, task.Id, id, linkedAt, stage)
	}

	// Done -> Ready -> Start.
	d.must(t, http.MethodPatch, path, map[string]string{"status": "done"}, nil)
	d.must(t, http.MethodPatch, path, map[string]string{"status": "ready"}, nil)
	restart("Done reopen")

	// Cancelled -> Ready -> Start.
	d.must(t, http.MethodPatch, path, map[string]string{"status": "cancelled"}, nil)
	d.must(t, http.MethodPatch, path, map[string]string{"status": "ready"}, nil)
	restart("Cancelled reopen")
}

func TestUserReassignsTaskAwayAndBackToTheOriginalSession(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	q := sqlc.New(conn)
	ctx := t.Context()
	d.setModel(t, "echo")
	coder := d.createCoder(t)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Move between bots", "status": "in_progress", "assigneeBotId": "default",
	}, &task, http.StatusCreated)
	id := *task.ResponsibleSessionId
	waitQuiet(t, conn)
	project := t.TempDir()
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/project", id), map[string]string{"cwd": project}, nil)
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{
		"provider": "faux", "modelId": "think", "thinkingLevel": "high",
	}, nil)
	path := "/api/tasks/" + task.Key
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	linkedAt := detail.Sessions[0].LinkedAt

	reassign := func(botID string) int64 {
		t.Helper()
		var moved api.TaskSummary
		d.must(t, http.MethodPatch, path, map[string]string{"assigneeBotId": botID}, &moved)
		if moved.AssigneeBotId != botID || moved.ResponsibleSessionId == nil {
			t.Fatalf("reassign to %s: %+v", botID, moved)
		}
		waitQuiet(t, conn)
		return *moved.ResponsibleSessionId
	}
	monitors := fmt.Sprintf("/api/bots/default/sessions/%d/monitors", id)
	var wait api.Monitor
	d.must(t, http.MethodPost, monitors, map[string]any{"taskId": task.Key, "wait": true, "prompt": "Review"}, &wait, http.StatusCreated)
	otherID := reassign(coder.ID)
	if otherID == id {
		t.Fatalf("reassigning to Coder reused the old Bot Session %d", id)
	}
	if got, err := q.GetSession(ctx, otherID); err != nil || got.BotID != coder.ID {
		t.Fatalf("Coder Session = %+v, %v", got, err)
	}
	if back := reassign("default"); back != id {
		t.Fatalf("returning to default reused Session %d, want %d", back, id)
	}
	// Reusing a Session must not authorize a release from the retired generation.
	d.must(t, http.MethodPatch, monitors+"/"+wait.Id, map[string]string{"action": "resume"}, nil, http.StatusConflict)
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Blockers) != 0 {
		t.Fatalf("retired wait followed reassignment: %+v", detail.Blockers)
	}
	got, err := q.GetSession(ctx, id)
	if err != nil || got.Cwd != project || got.ModelID != "think" || got.ThinkingLevel != "high" {
		t.Fatalf("original Session settings changed: %+v, %v", got, err)
	}
	if again := reassign(coder.ID); again != otherID {
		t.Fatalf("second move to Coder reused Session %d, want %d", again, otherID)
	}
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Sessions) != 2 || detail.Sessions[0].SessionId != id || detail.Sessions[0].LinkedAt != linkedAt ||
		detail.Sessions[1].SessionId != otherID || detail.Sessions[1].LinkedAt == 0 {
		t.Fatalf("Session links after moves = %+v", detail.Sessions)
	}
}

func TestUserCannotUseAutomationToBypassTaskScopeAndCanContinueDelivery(t *testing.T) {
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

	// Automation targeting a delivery Session is still rejected.
	resp := d.request(t, http.MethodPost, routinesPath, taskJSON(t, boundRoutine(chat, "A schedule may not inherit delivery scope")), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode < 400 {
		t.Fatalf("unexpected bypass through %s: %d", routinesPath, resp.StatusCode)
	}

	// Continue on an active delivery Session binds its receipt to the Task generation,
	// so session_new and task_update work after recovering from a failed turn.
	d.setModel(t, "spawn")
	d.send(t, chat, "session_new "+taskJSON(t, map[string]any{"title": "Continued worker", "message": "hello"}))
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	continueID := uuid.NewV7().String()
	d.must(t, http.MethodPost, sessionPath(chat, "continue"), map[string]string{"id": continueID}, nil, http.StatusAccepted)
	waitQuiet(t, conn)
	var children int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sessions WHERE parent_id = ?`, chat).Scan(&children); err != nil || children != 1 {
		t.Fatalf("children spawned via Continue = %d, %v; want 1", children, err)
	}

	d.setModel(t, "spawn")
	d.send(t, chat, "task_update "+taskJSON(t, map[string]any{"id": task.Key, "status": "in_review", "result": "Completed after continue"}))
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	d.must(t, http.MethodPost, sessionPath(chat, "continue"), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	waitQuiet(t, conn)
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Status != api.TaskStatusInReview {
		t.Fatalf("Task status after delivery Continue task_update = %q, want in_review", detail.Task.Status)
	}

	// A stopped delivery Session is fenced: Continue on the retired Session does not restore
	// delivery scope (Rule B Submit such as in_review stays forbidden).
	d.setModel(t, "echo")
	var fenced api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Fenced after stop", "assigneeBotId": "default", "status": "in_progress",
	}, &fenced, http.StatusCreated)
	oldChat := *fenced.ResponsibleSessionId
	waitQuiet(t, conn)
	d.setModel(t, "spawn")
	d.send(t, oldChat, "task_update "+taskJSON(t, map[string]any{"id": fenced.Key, "status": "in_review", "result": "Should be fenced"}))
	waitQuiet(t, conn)
	d.must(t, http.MethodPatch, "/api/tasks/"+fenced.Key, map[string]string{"deliveryAction": "stop"}, nil)
	waitQuiet(t, conn)
	d.setModel(t, "tool-retry")
	d.must(t, http.MethodPost, sessionPath(oldChat, "continue"), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	waitQuiet(t, conn)
	var afterFenced api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+fenced.Key, nil, &afterFenced)
	if afterFenced.Task.Status != api.TaskStatusReady {
		t.Fatalf("fenced Task status after retired Session Continue = %q, want ready", afterFenced.Task.Status)
	}
}

func TestUserStopsARunningTaskCheckAndResumesOnTheSameSession(t *testing.T) {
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
		call := "monitor_create " + taskJSON(t, map[string]any{"command": command, "prompt": prompt, "delaySeconds": 60})
		if got := taskTurn(t, d, session, call); !strings.Contains(got, `"type":"check"`) {
			t.Fatalf("check did not register: %s", got)
		}
		var monitor string
		if err := conn.QueryRowContext(t.Context(), `SELECT id FROM monitors WHERE session_id=? AND prompt=? AND state='scheduled' ORDER BY rowid DESC LIMIT 1`, session, prompt).Scan(&monitor); err != nil {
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
	d.must(t, http.MethodPatch, path, map[string]string{"status": "in_progress"}, &resumed)
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId != id {
		t.Fatalf("resume must reuse Session %d: %+v", id, resumed)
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
	if fresh == old {
		t.Fatalf("fresh check returned old Monitor %q", old)
	}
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
		 count(*) FILTER (WHERE source = 'task' AND instr(content, ?)>0 AND instr(content, ?)>0),
		 count(*) FILTER (WHERE source = 'wake') FROM submissions WHERE session_id=?`, prompt, "monitor:"+fresh, *resumed.ResponsibleSessionId).Scan(&scoped, &raw)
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
	call := "monitor_create " + taskJSON(t, map[string]any{"command": command, "wake": "none"})
	if got := taskTurn(t, d, id, call); !strings.Contains(got, `"id":"command-`) {
		t.Fatalf("process start: %s", got)
	}
	waitTaskFile(t, filepath.Join(dir, "silent-task-process.output"))
	var priorWakes int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE source = 'wake' AND id LIKE 'task-attention:' || ? || ':%:stopped:%'`, task.Id).Scan(&priorWakes); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "silent-task-process.gate"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "silent completion reconciles without duplicates", func() (bool, any) {
		var exited, forbidden, mainWakes int
		var attention string
		err := conn.QueryRowContext(t.Context(), `SELECT attention_reason,
		(SELECT count(*) FROM monitors WHERE session_id=? AND state='exited'),
		(SELECT count(*) FROM submissions WHERE session_id=? AND (source = 'wake' OR instr(content, 'process_ended')>0)),
		(SELECT count(*) FROM submissions WHERE source = 'wake' AND id LIKE 'task-attention:' || ? || ':%:stopped:%')
		FROM tasks WHERE id=?`, id, id, task.Id, task.Id).Scan(&attention, &exited, &forbidden, &mainWakes)
		return err == nil && exited == 1 && forbidden == 0 && mainWakes == priorWakes+1 && attention == "stopped", fmt.Sprintf("exited=%d wakes=%d mainWakes=%d prior=%d attention=%s err=%v", exited, forbidden, mainWakes, priorWakes, attention, err)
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
	taskToolJSON(t, d, id, "monitor_create", map[string]any{"prompt": prompt, "delaySeconds": 60}, &reminder)
	if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET due_at=? WHERE id=?`, time.Now().UnixMilli(), strings.TrimPrefix(reminder.Id, "schedule-")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "one reminder decision with prompt and no raw wake", func() (bool, any) {
		var notice, raw int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE source = 'task' AND instr(content, 'monitor_ended')>0 AND instr(content, ?)>0), count(*) FILTER (WHERE source = 'wake') FROM submissions WHERE session_id=?`, prompt, id).Scan(&notice, &raw)
		return err == nil && notice == 1 && raw == 0, fmt.Sprintf("scoped=%d raw=%d err=%v", notice, raw, err)
	})
}

func waitOneCurrentAssignedWake(t *testing.T, conn *sql.DB, taskID string, sessionID int64) {
	t.Helper()
	eventually(t, "one current assigned wake admitted and settled", func() (bool, any) {
		var total, settled int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*),
			count(*) FILTER (WHERE s.admitted_at IS NOT NULL AND s.status = 'done' AND s.settled_at IS NOT NULL)
			FROM submissions s JOIN task_inputs i ON i.submission_id = s.id
			JOIN tasks t ON t.id = i.task_id AND t.generation = i.generation
			WHERE t.id = ? AND s.session_id = ? AND s.source = 'task' AND instr(s.content, '"reason":"assigned"') > 0`,
			taskID, sessionID).Scan(&total, &settled)
		return err == nil && total == 1 && settled == 1, fmt.Sprintf("total=%d settled=%d err=%v", total, settled, err)
	})
}

func assertTaskRestartReusesSession(t *testing.T, d *dex, conn *sql.DB, q *sqlc.Queries, path string, taskID string, id, linkedAt int64, stage string) {
	t.Helper()
	var resumed api.TaskSummary
	d.must(t, http.MethodPatch, path, map[string]string{"status": "in_progress"}, &resumed)
	if resumed.ResponsibleSessionId == nil || *resumed.ResponsibleSessionId != id {
		t.Fatalf("%s must reuse Session %d, got %v", stage, id, resumed.ResponsibleSessionId)
	}
	waitOneCurrentAssignedWake(t, conn, taskID, id)
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Sessions) != 1 || detail.Sessions[0].SessionId != id || detail.Sessions[0].LinkedAt != linkedAt {
		t.Fatalf("%s changed Session links: %+v", stage, detail.Sessions)
	}
	if got, err := q.GetSession(t.Context(), id); err != nil || got.AbortPending != 0 {
		t.Fatalf("%s did not reconcile old cancellation: %+v, %v", stage, got, err)
	}
}

func TestUserRejectsInvalidTaskSessionBeforeDelivery(t *testing.T) {
	t.Parallel()
	// Given a Bot with a working default model.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	// When an override selects an unknown Runner, neither creation mode may use the default.
	for _, status := range []string{"ready", "in_progress"} {
		d.must(t, http.MethodPost, "/api/tasks", map[string]any{
			"title": "Invalid environment", "status": status, "assigneeBotId": "default",
			"sessionSettings": map[string]string{"runnerId": "missing-runner"},
		}, nil, http.StatusBadRequest)
	}
	for _, settings := range []map[string]string{
		{"provider": "faux", "modelId": "missing-model"},
		{"provider": "missing-provider"},
		{"thinkingLevel": "high"},
		{"cwd": "relative/path"},
	} {
		d.must(t, http.MethodPost, "/api/tasks", map[string]any{"title": "Rejected override", "status": "in_progress", "assigneeBotId": "default", "sessionSettings": settings}, nil, http.StatusBadRequest)
	}
	// Then no Task or first delivery was committed.
	var list api.ListTasks200JSONResponse
	d.must(t, http.MethodGet, "/api/tasks", nil, &list)
	if len(list.Tasks) != 0 {
		t.Fatalf("unexpected Tasks: %+v", list.Tasks)
	}
}

func TestUserCreatesConfiguredTask(t *testing.T) {
	t.Parallel()
	// Given a local Bot and a separate SSH project.
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: ssh.SSHProgram})
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{"name": "Delivery", "kind": "ssh", "config": map[string]string{"host": "delivery.test", "user": "dev"}}, &remote, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+remote.ID+"/test", nil, nil)
	project := filepath.Join(ssh.RemoteHome, "project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	settings := map[string]string{"provider": "faux", "modelId": "execution-probe", "thinkingLevel": "high", "runnerId": remote.ID, "cwd": project}
	create := func(status string) api.TaskSummary {
		t.Helper()
		var task api.TaskSummary
		d.must(t, http.MethodPost, "/api/tasks", map[string]any{"title": "Check first turn", "assigneeBotId": "default", "status": status, "sessionSettings": settings}, &task, http.StatusCreated)
		return task
	}
	// When the Owner starts immediately or from Ready.
	for _, status := range []string{"ready", "in_progress"} {
		task := create(status)
		if status == "ready" {
			if task.ResponsibleSessionId != nil {
				t.Fatal("Ready started delivery")
			}
			d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"status": "in_progress"}, &task)
		}
		// Then the first model response includes the selected effort and real shell output.
		id := *task.ResponsibleSessionId
		waitOneCurrentAssignedWake(t, conn, task.Id, id)
		var answer string
		if err := conn.QueryRowContext(t.Context(), "SELECT answer FROM submissions WHERE session_id=? AND source='task' ORDER BY created_at LIMIT 1", id).Scan(&answer); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s first response: %s", status, answer)
		if answer != "execution-probe high ssh-fake-ok "+project {
			t.Fatalf("wrong execution: %q", answer)
		}
	}
	// A snapshot keeps the caller's directory when the Runner changes.
	source := d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/project", source), map[string]string{"cwd": project}, nil)
	inherited := map[string]any{"title": "Change Runner", "inheritSession": true, "sessionSettings": map[string]string{"runnerId": remote.ID, "provider": "faux", "modelId": "execution-probe", "thinkingLevel": "medium"}, "status": "in_progress"}
	var snapshot struct {
		ID        string `json:"id"`
		SessionID int64  `json:"responsibleSessionId"`
	}
	taskToolJSON(t, d, source, "task_new", inherited, &snapshot)
	waitOneCurrentAssignedWake(t, conn, snapshot.ID, snapshot.SessionID)
	var answer string
	if err := conn.QueryRowContext(t.Context(), "SELECT answer FROM submissions WHERE session_id=? AND source='task' ORDER BY created_at LIMIT 1", snapshot.SessionID).Scan(&answer); err != nil {
		t.Fatal(err)
	}
	if answer != "execution-probe medium ssh-fake-ok "+project {
		t.Fatalf("wrong inherited execution: %q", answer)
	}
	t.Logf("changed Runner first response: %s", answer)
	// A removed directory blocks the start without an input or a linked Session.
	pending := create("ready")
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPatch, "/api/tasks/"+pending.Key, map[string]string{"status": "in_progress"}, nil, http.StatusBadRequest)
	if count(t, conn, "SELECT count(*) FROM task_inputs WHERE task_id=?", pending.Id) != 0 || count(t, conn, "SELECT count(*) FROM task_sessions WHERE task_id=?", pending.Id) != 0 {
		t.Fatal("invalid project started delivery")
	}

	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodDelete, "/api/settings/runners/"+remote.ID, nil, nil)
	if got := taskTool(t, d, source, "task_new", inherited); !strings.Contains(got, "Runner") {
		t.Fatalf("removed Runner: %s", got)
	}
	d.must(t, http.MethodPatch, "/api/tasks/"+pending.Key, map[string]string{"status": "in_progress"}, nil, http.StatusBadRequest)
	if count(t, conn, "SELECT count(*) FROM task_inputs WHERE task_id=?", pending.Id) != 0 {
		t.Fatal("removed Runner started delivery")
	}
}

func TestUserCannotStartConfiguredTaskInHistorySession(t *testing.T) {
	t.Parallel()
	// Given a Ready Task with a manually linked top-level conversation.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	chat := d.newSession(t).ID
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"title": "Keep the project isolated", "assigneeBotId": "default",
		"sessionSettings": map[string]string{"provider": "faux", "modelId": "think", "thinkingLevel": "high", "cwd": t.TempDir()},
	}, &task, http.StatusCreated)
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO task_sessions (task_id,session_id,linked_at) VALUES (?,?,1)", task.Id, chat); err != nil {
		t.Fatal(err)
	}
	// When the Owner starts it, a history link cannot authorize delivery with different settings.
	status, body := d.call(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"status": "in_progress"})
	if status != http.StatusBadRequest || !strings.Contains(body, "linked Session") {
		t.Fatalf("start: %d %s", status, body)
	}
	// Then the transaction leaves the conversation unchanged and queues no input.
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Status != api.TaskStatusReady || detail.Task.ResponsibleSessionId != nil ||
		count(t, conn, "SELECT count(*) FROM submissions WHERE session_id=?", chat) != 0 ||
		count(t, conn, "SELECT count(*) FROM sessions WHERE id=? AND model_id='' AND cwd=''", chat) != 1 {
		t.Fatal("the history Session changed or received an input")
	}
}

func TestUserCannotStartTaskOnDisconnectedSSHWithoutDirectory(t *testing.T) {
	t.Parallel()
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Home: t.TempDir(), SSHProgram: ssh.SSHProgram})
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{"name": "Delivery", "kind": "ssh", "config": map[string]string{"host": "delivery.test", "user": "dev"}}, &remote, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners/"+remote.ID+"/test", nil, nil)
	var task api.TaskSummary
	body := map[string]any{"title": "Requires SSH", "assigneeBotId": "default", "status": "ready", "sessionSettings": map[string]string{"runnerId": remote.ID}}
	d.must(t, http.MethodPost, "/api/tasks", body, &task, http.StatusCreated)
	if err := os.Remove(ssh.SSHProgram); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"status": "in_progress"}, nil, http.StatusBadRequest)
	body["status"] = "in_progress"
	d.must(t, http.MethodPost, "/api/tasks", body, nil, http.StatusBadRequest)
	if count(t, conn, "SELECT count(*) FROM task_inputs") != 0 {
		t.Fatal("offline SSH accepted a task input")
	}
}

func TestUserRestartsTaskWithSessionSettings(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"legacy", "cwd only"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			d.setModel(t, "echo")
			conn := sessionDB(t, d)
			var task api.TaskSummary
			body := map[string]any{"title": name, "assigneeBotId": "default", "status": "in_progress"}
			var cwd string
			if name == "cwd only" {
				cwd = t.TempDir()
				body["sessionSettings"] = map[string]string{"cwd": cwd}
			}
			d.must(t, http.MethodPost, "/api/tasks", body, &task, http.StatusCreated)
			id := *task.ResponsibleSessionId
			waitOneCurrentAssignedWake(t, conn, task.Id, id)
			path := "/api/tasks/" + task.Key
			d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "stop"}, nil)
			d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": "faux", "modelId": "echo", "thinkingLevel": "high"}, nil)
			d.must(t, http.MethodPatch, path, map[string]string{"status": "in_progress"}, &task)
			waitOneCurrentAssignedWake(t, conn, task.Id, id)
			saved, err := sqlc.New(conn).GetSession(t.Context(), id)
			if err != nil || saved.ModelProvider != "faux" || saved.ModelID != "echo" || saved.ThinkingLevel != "high" || saved.Cwd != cwd {
				t.Fatalf("restart changed Session settings: %q/%q %q cwd=%q err=%v", saved.ModelProvider, saved.ModelID, saved.ThinkingLevel, saved.Cwd, err)
			}
		})
	}
}

func TestUserStartsTaskWithBotThinkingAndLocationOverride(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	cwd := t.TempDir()
	body := map[string]any{"title": "Use Bot defaults", "assigneeBotId": "default", "sessionSettings": map[string]string{"cwd": cwd}}
	// A location override still requires an available Bot model.
	d.must(t, http.MethodPost, "/api/tasks", body, nil, http.StatusBadRequest)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "faux", "modelId": "echo", "thinkingLevel": "high"}, nil)
	for _, status := range []string{"ready", "in_progress"} {
		body["status"] = status
		for field, value := range map[string]string{"cwd": cwd, "runnerId": "local"} {
			t.Run(status+"/"+field, func(t *testing.T) {
				body["sessionSettings"] = map[string]string{field: value}
				var task api.TaskSummary
				d.must(t, http.MethodPost, "/api/tasks", body, &task, http.StatusCreated)
				if status == "ready" {
					if task.ResponsibleSessionId != nil {
						t.Fatal("Ready started delivery")
					}
					d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"status": "in_progress"}, &task)
				}
				waitOneCurrentAssignedWake(t, conn, task.Id, *task.ResponsibleSessionId)
			})
		}
		// The same effort supplied by the caller is a strict Task override.
		body["sessionSettings"] = map[string]string{"cwd": cwd, "thinkingLevel": "high"}
		d.must(t, http.MethodPost, "/api/tasks", body, nil, http.StatusBadRequest)
	}
}
