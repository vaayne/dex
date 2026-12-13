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

	"github.com/recally-io/dex/internal/api"
)

// waitQuiet waits until no input is pending in any Session, so nothing can still pick up the Task.
func waitQuiet(t *testing.T, conn *sql.DB) {
	t.Helper()
	eventually(t, "no pending input in any Session", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE status = 'pending'`).Scan(&n)
		return err == nil && n == 0, fmt.Sprintf("pending=%d err=%v", n, err)
	})
}

// waitSettled waits until an input is no longer pending and returns its status and reason.
func waitSettled(t *testing.T, conn *sql.DB, id string) string {
	t.Helper()
	var state string
	eventually(t, "input "+id+" settles", func() (bool, any) {
		var status, reason, answer string
		err := conn.QueryRowContext(t.Context(), `SELECT status, coalesce(reason, ''), substr(coalesce(answer, ''), 1, 80) FROM submissions WHERE id = ?`, id).Scan(&status, &reason, &answer)
		state = status + "/" + reason + "/" + answer
		return err == nil && status != "pending", fmt.Sprintf("state=%s err=%v", state, err)
	})
	return state
}

func TestUserRestartKeepsRecoveryBudgetAndDoesNotReplayAnEffect(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDex(t, dataDir, "")
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "A plan without evidence", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	chat := *task.ResponsibleSessionId
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	recoveries := func(conn *sql.DB) int {
		return count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND id LIKE 'task-recovery:%'`, chat)
	}
	if got := recoveries(conn); got != 1 {
		t.Fatalf("a text-only decision must get one recovery input, got %d", got)
	}

	// An unrelated foreground read can have a process effect in ordinary Main.
	dir := t.TempDir()
	marks := filepath.Join(dir, "marks")
	main := d.mainSession(t)
	d.setModel(t, "bash")
	held := d.send(t, main, "printf r >> '"+marks+"'; "+taskGate(t, dir, "restart-hold"))
	waitTaskFile(t, filepath.Join(dir, "restart-hold.pid"))
	queued := d.send(t, main, "echo queued-after-restart")
	d.stop()
	d = startDex(t, dataDir, "")
	d.setModel(t, "echo")
	releaseResultGate(t, dir, "restart-hold")
	conn = sessionDB(t, d)
	_ = waitSettled(t, conn, held)
	if state := waitSettled(t, conn, queued); !strings.HasPrefix(state, "done/") {
		t.Fatalf("restart lost the queued ordinary input: %s", state)
	}
	waitQuiet(t, conn)
	data, err := os.ReadFile(marks)
	if err != nil || string(data) != "r" || recoveries(conn) != 1 {
		t.Fatalf("restart repeated effect or recovery: marks=%q recoveries=%d, err=%v", data, recoveries(conn), err)
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.AttentionReason == nil || *detail.Task.AttentionReason != "recovery_exhausted" {
		t.Fatalf("the recovery decision must leave explicit Owner attention: %+v", detail.Task)
	}
}

func TestUserAdvisorResultReturnsOnceAndCannotDuplicateRecovery(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Evaluate the plan", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	chat := *task.ResponsibleSessionId
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	d.setModel(t, "tool")
	path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", chat)
	message := map[string]string{"id": uuid.NewV7().String(), "taskId": task.Key, "text": "session_new " + taskJSON(t, map[string]string{
		"title": "Advisor", "provider": "faux", "modelId": "echo", "message": "Report what remains unverified",
	})}
	d.must(t, http.MethodPost, path, message, nil, http.StatusAccepted)
	advisor := waitExecution(t, conn, chat, "Advisor", "done")
	_ = waitSettled(t, conn, advisor.ResultID)
	d.must(t, http.MethodPost, path, message, nil, http.StatusAccepted)
	waitQuiet(t, conn)
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND kind = 'session_result'`, chat); got != 1 {
		t.Fatalf("want one direct-parent result after replay, got %d", got)
	}
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND id LIKE 'task-recovery:%'`, chat); got != 1 {
		t.Fatalf("an Advisor answer is evidence, not a new recovery budget: %d", got)
	}
	if got := count(t, conn, `SELECT count(*) FROM sessions WHERE parent_id = ?`, chat); got != 1 {
		t.Fatalf("replay created another Worker: %d", got)
	}
}
