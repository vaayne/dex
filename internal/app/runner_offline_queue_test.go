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
)

// putRunner saves the default bot with runnerID and returns the status and the body.
func putRunner(t *testing.T, d *dex, runnerID string) (int, string) {
	t.Helper()
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.RunnerID = runnerID
	return d.call(t, http.MethodPut, "/api/bots/default", bot)
}

// moveBot saves the default bot with runnerID until it succeeds. A 409 can mean that admission
// holds the bot's fence for a moment; any other status fails.
func moveBot(t *testing.T, d *dex, runnerID string) {
	t.Helper()
	eventually(t, "the move of the bot", func() (bool, any) {
		status, body := putRunner(t, d, runnerID)
		if status != http.StatusOK && status != http.StatusConflict {
			t.Fatalf("save runner: %d %s", status, body)
		}
		return status == http.StatusOK, fmt.Sprintf("%d %s", status, body)
	})
}

type queuedReceipt struct {
	id, status, sourceKey string
	admitted              bool
}

func queuedReceipts(t *testing.T, conn *sql.DB, sessionID int64) []queuedReceipt {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), `SELECT id, status, coalesce(source_key, ''), admitted_at IS NOT NULL FROM submissions WHERE session_id = ? ORDER BY rowid`, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []queuedReceipt
	for rows.Next() {
		var r queuedReceipt
		if err := rows.Scan(&r.id, &r.status, &r.sourceKey, &r.admitted); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestUserMovesQueuedInputFromAnOfflineRunner covers a bot whose default Runner went offline while
// Main had a Web and a Telegram message waiting. Neither reached native execution. The owner moves
// the bot to another online Runner without a withdrawal.
func TestUserMovesQueuedInputFromAnOfflineRunner(t *testing.T) {
	t.Parallel()
	// Given a bot on a laptop, a second online machine, and a Telegram owner of Main.
	dir := t.TempDir()
	f := newFakeTelegram(t)
	d := startTelegram(t, f, dir, 42)
	laptop := enrollMachine(t, d)
	laptop.connect(d)
	useMachine(t, d, laptop, "bash")
	desktop := addMachine(t, d, "Desktop")
	status, token := desktop.pair(d, desktop.issue(d))
	if status != http.StatusOK || token == "" {
		t.Fatalf("desktop enrollment returned %d", status)
	}
	desktop.token = token
	desktop.connect(d)
	conn := taskResultDB(t, dir)
	main := d.mainSession(t)
	project := filepath.Join(laptop.botWorkspace("default"), "old-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/project", main), map[string]string{"cwd": project}, nil)
	assertProject(t, d, main, project)

	// And the laptop is offline while Main receives a Web message and then a Telegram message, and
	// a session that selects the laptop explicitly waits with a file for it.
	laptop.disconnect()
	laptop.waitOnline(d, false)
	pinned := d.newSession(t).ID
	pinnedPath := fmt.Sprintf("/api/bots/default/sessions/%d", pinned)
	d.must(t, http.MethodPut, pinnedPath+"/runner", map[string]string{"runnerId": laptop.envID}, nil)
	file := d.mustUpload(t, "note.txt", []byte("pinned file"))
	d.must(t, http.MethodPost, pinnedPath+"/messages", map[string]any{"id": uuid.NewV7().String(), "text": "pinned note", "attachments": []string{file.ID}}, nil, http.StatusAccepted)
	webID := d.send(t, main, "printf web >> order.txt; cat order.txt")
	f.message(1, 42, 7, "printf ,telegram >> order.txt; cat order.txt")
	var before []queuedReceipt
	eventually(t, "both Main messages wait before admission", func() (bool, any) {
		before = queuedReceipts(t, conn, main)
		ok := len(before) == 2 && before[0].id == webID && before[1].sourceKey != ""
		for _, r := range before {
			ok = ok && r.status == "pending" && !r.admitted
		}
		return ok, before
	})

	// When the owner saves the bot with the desktop as its Runner.
	moveBot(t, d, desktop.envID)

	// Then both messages run once, in receipt order, on the desktop, with their own receipts, and
	// Telegram gets the answer to its message.
	if got := f.next(t).Text; got != "bash: web,telegram" {
		t.Fatalf("Telegram answer after the move: %q", got)
	}
	d.watch(t, main).until(t, "both answers on Main", answered("bash: web,telegram"))
	if got, err := os.ReadFile(filepath.Join(desktop.botWorkspace("default"), "order.txt")); err != nil || string(got) != "web,telegram" {
		t.Fatalf("desktop order.txt = %q (err %v)", got, err)
	}
	if _, err := os.Stat(filepath.Join(laptop.botWorkspace("default"), "order.txt")); err == nil {
		t.Fatal("a moved message ran on the laptop")
	}
	eventually(t, "both receipts done", func() (bool, any) {
		after := queuedReceipts(t, conn, main)
		if len(after) != len(before) {
			return false, after
		}
		ok := true
		for i, r := range after {
			ok = ok && r.id == before[i].id && r.sourceKey == before[i].sourceKey && r.status == "done"
		}
		return ok, after
	})

	// And Main still follows the bot with no project, and the pinned session keeps the laptop and
	// its message.
	type sessionState struct {
		RunnerID string `json:"runnerId"`
		Cwd      string `json:"cwd"`
		Busy     bool   `json:"busy"`
	}
	var info sessionState
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &info)
	if info.RunnerID != "" || info.Cwd != "" {
		t.Fatalf("Main after the move: %+v", info)
	}
	d.must(t, http.MethodGet, pinnedPath, nil, &info)
	if info.RunnerID != laptop.envID || !info.Busy {
		t.Fatalf("pinned session after the move: %+v", info)
	}

	// When dex restarts, the laptop comes back, Telegram delivers the first update again, and the
	// owner asks for the file.
	desktop.disconnect()
	d.stop()
	f2 := newFakeTelegram(t)
	d2 := startTelegram(t, f2, dir, 42)
	d2.setModel(t, "bash")
	laptop.connect(d2)
	desktop.connect(d2)
	f2.message(1, 42, 7, "printf ,telegram >> order.txt; cat order.txt")
	f2.message(2, 42, 7, "cat order.txt")

	// Then the redelivery does not run again, and the pinned message reaches the laptop.
	if got := f2.next(t).Text; got != "bash: web,telegram" {
		t.Fatalf("answer after the redelivery: %q", got)
	}
	eventually(t, "pinned message settled on the laptop", func() (bool, any) {
		var info sessionState
		d2.must(t, http.MethodGet, pinnedPath, nil, &info)
		return info.RunnerID == laptop.envID && !info.Busy, info
	})
}

// TestUserCannotMoveInputThatNativeExecutionHas covers a message that native execution ran while
// the control database refused its admission marker. The marker is missing, so only native state
// shows that the message must not run again in another Runner.
func TestUserCannotMoveInputThatNativeExecutionHas(t *testing.T) {
	t.Parallel()
	// Given a local session whose second message ran in native execution without its marker.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "bash")
	write := controlWriteDB(t, dir)
	session := d.newSession(t).ID
	run := newGatedRun(t, "run")
	firstID := d.send(t, session, run.command)
	run.waitStarted(t)
	secondID := uuid.NewV7().String()
	execSQL(t, write, fmt.Sprintf(`CREATE TRIGGER block_marker BEFORE UPDATE OF admitted_at ON submissions WHEN OLD.id = '%s' BEGIN SELECT RAISE(FAIL, 'admission marker unavailable'); END`, secondID))
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", session), map[string]string{"id": secondID, "text": "echo second"}, nil, http.StatusAccepted)
	w := d.watch(t, session)
	w.until(t, "second message in the native queue", queuedItem(secondID))
	run.open()
	w.until(t, "second answer", answered("bash: second"))
	eventually(t, "only the second receipt pending", func() (bool, any) {
		status, _, _ := receiptState(t, write, firstID)
		return status == "done", status
	})
	var admitted sql.NullInt64
	if err := write.QueryRowContext(t.Context(), `SELECT admitted_at FROM submissions WHERE id = ?`, secondID).Scan(&admitted); err != nil || admitted.Valid {
		t.Fatalf("the admission marker must be missing: %v %v", admitted, err)
	}
	desktop := addMachine(t, d, "Desktop")

	// When the owner moves the bot, then dex refuses, and nothing changes.
	if status, body := putRunner(t, d, desktop.envID); status != http.StatusConflict {
		t.Fatalf("move with native input: %d %s", status, body)
	}
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	if status, _, _ := receiptState(t, write, secondID); bot.RunnerID != "" || status != "pending" {
		t.Fatalf("a refused move changed the bot %q or the receipt %s", bot.RunnerID, status)
	}

	// When the marker can be written, the receipt settles, the move succeeds, and the message ran once.
	execSQL(t, write, `DROP TRIGGER block_marker`)
	eventually(t, "the second receipt done", func() (bool, any) {
		status, reason, _ := receiptState(t, write, secondID)
		return status == "done", status + " " + reason
	})
	moveBot(t, d, desktop.envID)
	answers := 0
	for _, it := range w.tr.items {
		if it.Kind == "assistant" && it.Text == "bash: second" {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("second answers: %d", answers)
	}
}

// TestUserSeesProcessesAndUnfinishedStopsBlockARunnerChange covers work that cannot move: a running
// Process, and a session Stop that settled its input before native cancellation ended.
func TestUserSeesProcessesAndUnfinishedStopsBlockARunnerChange(t *testing.T) {
	t.Parallel()
	// Given a local session with a running Process, and another saved Runner.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	write := controlWriteDB(t, dir)
	conn := taskResultDB(t, dir)
	session := bgSession(t, d)
	leader := filepath.Join(dir, "leader.pid")
	info := bgStart(t, d, session, map[string]any{"command": fmt.Sprintf("echo $$ > %s; exec sleep 300", leader), "wake": "lines"})
	killAtEnd(t, pidFile(t, leader))
	// The receipt of the tool turn settles after its answer shows.
	d.awaitIdle(t, session)
	desktop := enrollMachine(t, d)
	desktop.connect(d)
	saveMachineACP(t, d, desktop, machineACPInput(t, desktop))
	settingsPath := sessionPath(session, "settings")
	runnerPath := sessionPath(session, "runner")
	model := map[string]string{"provider": acpProviderID, "modelId": "model-a"}
	project := t.TempDir()
	d.must(t, http.MethodPut, sessionPath(session, "project"), map[string]string{"cwd": project}, nil)
	d.must(t, http.MethodPatch, settingsPath, model, nil, http.StatusConflict)
	assertProject(t, d, session, project)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	priorModel := bot.ModelID
	bot.Provider, bot.ModelID = acpProviderID, "model-a"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil, http.StatusConflict)
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	if bot.RunnerID != "" || bot.ModelID != priorModel {
		t.Fatalf("refused Bot save changed its settings: %+v", bot)
	}
	assertProject(t, d, session, project)

	// When the owner moves the bot, then the Process blocks, and the move does not stop it.
	if status, body := putRunner(t, d, desktop.envID); status != http.StatusConflict || !strings.Contains(body, "wait for 1 items") {
		t.Fatalf("move with a Process: %d %s", status, body)
	}
	if state, _ := bgRow(t, conn, info.ID); state != "running" {
		t.Fatalf("the refused move changed the Process: %s", state)
	}

	// When the owner stops the session, and native cancellation cannot record its end yet.
	execSQL(t, write, `CREATE TRIGGER hold_abort BEFORE UPDATE OF abort_pending ON sessions WHEN OLD.abort_pending = 1 AND NEW.abort_pending = 0 BEGIN SELECT RAISE(FAIL, 'native stop not recorded'); END`)
	d.call(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", session), nil)
	waitBgState(t, conn, info.ID, "stopped")

	// Then the Stop still blocks the move, although no input or Process is left.
	d.must(t, http.MethodPut, runnerPath, map[string]string{"runnerId": desktop.envID}, nil, http.StatusConflict)
	if status, body := putRunner(t, d, desktop.envID); status != http.StatusConflict {
		t.Fatalf("move during a Stop: %d %s", status, body)
	}

	// When native cancellation records its end, then the move succeeds.
	execSQL(t, write, `DROP TRIGGER hold_abort`)
	moveBot(t, d, desktop.envID)

	// A Process without a recorded start or end blocks a move, even with an empty queue.
	// Change the fixture only after the real process is gone.
	commandID := strings.TrimPrefix(info.ID, "command-")
	if _, err := write.ExecContext(t.Context(), `UPDATE background_commands SET state = 'starting' WHERE id = ?`, commandID); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, runnerPath, map[string]string{"runnerId": "local"}, nil, http.StatusConflict)
	if _, err := write.ExecContext(t.Context(), `UPDATE background_commands SET state = 'unknown' WHERE id = ?`, commandID); err != nil {
		t.Fatal(err)
	}
	assertACPRequestError(t, d, http.MethodPut, runnerPath, map[string]string{"runnerId": "local"},
		http.StatusConflict, "a Process might still run")
	if status, body := putRunner(t, d, ""); status != http.StatusConflict || !strings.Contains(body, "Process results are unknown") {
		t.Fatalf("move with an unknown Process result: %d %s", status, body)
	}
}
