package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/app"
)

// runnerBusy is the 409 body of a bot settings save that changes the default Runner while
// sessions that follow it still hold work. It is an ad hoc type, so the test reads only the
// contract.
type runnerBusy struct {
	Error     string          `json:"error"`
	Code      string          `json:"code"`
	Count     int64           `json:"count"`
	Truncated bool            `json:"truncated"`
	Blockers  []runnerBlocker `json:"blockers"`
}

type runnerBlocker struct {
	Kind         string `json:"kind"`
	SessionID    int64  `json:"sessionId"`
	InputID      string `json:"inputId"`
	ProcessID    string `json:"processId"`
	Source       string `json:"source"`
	Withdrawable bool   `json:"withdrawable"`
}

// putRunner saves the default bot with runnerID and returns the status and the body.
func putRunner(t *testing.T, d *dex, runnerID string) (int, string) {
	t.Helper()
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.RunnerID = runnerID
	return d.call(t, http.MethodPut, "/api/bots/default", bot)
}

// saveRunner is putRunner that must get status want. It decodes a 409 body.
func saveRunner(t *testing.T, d *dex, runnerID string, want int) (runnerBusy, string) {
	t.Helper()
	status, raw := putRunner(t, d, runnerID)
	if status != want {
		t.Fatalf("save runner %s: %d %s, want %d", runnerID, status, raw, want)
	}
	var busy runnerBusy
	if status == http.StatusConflict {
		if err := json.Unmarshal([]byte(raw), &busy); err != nil {
			t.Fatalf("409 body %s: %v", raw, err)
		}
	}
	return busy, raw
}

// recoveryPath is the withdrawal before admission of message id.
func recoveryPath(sessionID int64, id string) string {
	return withdrawPath(sessionID, url.PathEscape(id)) + "?beforeAdmission=true"
}

// TestUserSeesQueuedInputThatBlocksAMoveFromAnOfflineRunner covers a bot whose default Runner went
// offline while Main had one Web and one Telegram message waiting. Neither ran: both wait in
// business storage for the machine. The owner moves the bot to another online Runner.
func TestUserSeesQueuedInputThatBlocksAMoveFromAnOfflineRunner(t *testing.T) {
	t.Parallel()
	// Given a bot on a laptop, a second online machine, and a Telegram owner of Main.
	dir := t.TempDir()
	f := newFakeTelegram(t)
	d := startTelegram(t, f, dir, 42)
	laptop := enrollMachine(t, d)
	laptop.connect(d)
	useMachine(t, d, laptop, "echo")
	desktop := addMachine(t, d, "Desktop")
	status, token := desktop.pair(d, desktop.issue(d))
	if status != http.StatusOK || token == "" {
		t.Fatalf("desktop enrollment returned %d and token %q", status, token)
	}
	desktop.token = token
	desktop.connect(d)

	// And the laptop is offline while Main receives a Web message and a Telegram message, and a
	// session that selects the laptop explicitly waits with a file for it.
	laptop.disconnect()
	laptop.waitOnline(d, false)
	pinned := d.newSession(t).ID
	pinnedPath := fmt.Sprintf("/api/bots/default/sessions/%d", pinned)
	d.must(t, http.MethodPut, pinnedPath+"/runner", map[string]string{"runnerId": laptop.envID}, nil)
	file := d.mustUpload(t, "note.txt", []byte("pinned file"))
	d.must(t, http.MethodPost, pinnedPath+"/messages", map[string]any{"id": uuid.NewV7().String(), "text": "pinned note", "attachments": []string{file.ID}}, nil, http.StatusAccepted)
	main := d.mainSession(t)
	const webText, telegramText = "web note 5f1c for the laptop", "telegram note 9a2e for the laptop"
	webID := d.send(t, main, webText)
	f.message(1, 42, 7, telegramText)

	// When the owner saves the bot with the desktop as its Runner.
	var raw string
	eventually(t, "a busy save that counts both Main messages and not the pinned session", func() (bool, any) {
		var status int
		status, raw = putRunner(t, d, desktop.envID)
		if status == http.StatusOK {
			t.Fatalf("the bot moved while Main had queued input: %s", raw)
		}
		return status == http.StatusConflict && strings.Contains(raw, "wait for 2 items"), fmt.Sprintf("%d %s", status, raw)
	})

	// Then the existing guard refuses the move, and the refusal says what blocks it: both messages
	// on Main, before admission, each one withdrawable, without their text or their channel.
	var busy runnerBusy
	if err := json.Unmarshal([]byte(raw), &busy); err != nil {
		t.Fatalf("409 body %s: %v", raw, err)
	}
	if busy.Code != "runner_busy" || busy.Count != 2 || busy.Truncated || len(busy.Blockers) != 2 {
		t.Fatalf("409 has no typed blockers for the two queued messages: %s", raw)
	}
	sources := map[string]string{}
	for _, b := range busy.Blockers {
		if b.Kind != "pending_input" || b.SessionID != main || b.InputID == "" || !b.Withdrawable {
			t.Fatalf("blocker %+v, want a withdrawable pending_input on Main %d: %s", b, main, raw)
		}
		sources[b.InputID] = b.Source
	}
	telegramID := ""
	for id, source := range sources {
		if id != webID && source == "channel" {
			telegramID = id
		}
	}
	if len(sources) != 2 || sources[webID] != "web" || telegramID == "" {
		t.Fatalf("blocker sources %v, want the Web message %s and one channel message: %s", sources, webID, raw)
	}
	for _, text := range []string{webText, telegramText, "pinned", "note.txt", "telegram:"} {
		if strings.Contains(raw, text) {
			t.Fatalf("409 shows %q: %s", text, raw)
		}
	}

	// And a refresh reads the same work without a save.
	var refreshed runnerBusy
	d.must(t, http.MethodGet, "/api/bots/default/runner/blockers", nil, &refreshed)
	if refreshed.Count != busy.Count || len(refreshed.Blockers) != 2 || refreshed.Code != "" {
		t.Fatalf("refresh: %+v, want the 409 work %+v", refreshed, busy)
	}
	var unchanged apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &unchanged)
	if unchanged.RunnerID != laptop.envID {
		t.Fatalf("a refused save or a refresh changed the Runner to %q", unchanged.RunnerID)
	}

	// When the owner withdraws the Web message before admission, twice, and saves again.
	var once, twice withdrawn
	d.must(t, http.MethodPost, recoveryPath(main, webID), nil, &once)
	d.must(t, http.MethodPost, recoveryPath(main, webID), nil, &twice)
	if once.ID != webID || once.Text != webText || twice.ID != webID || twice.Text != webText {
		t.Fatalf("withdrawals %+v %+v", once, twice)
	}
	busy, raw = saveRunner(t, d, desktop.envID, http.StatusConflict)

	// Then only the Telegram message blocks.
	if busy.Count != 1 || len(busy.Blockers) != 1 || busy.Blockers[0] != (runnerBlocker{Kind: "pending_input", SessionID: main, InputID: telegramID, Source: "channel", Withdrawable: true}) {
		t.Fatalf("after one withdrawal: %s", raw)
	}

	// When the owner withdraws it too and saves again.
	d.must(t, http.MethodPost, recoveryPath(main, telegramID), nil, nil)
	saveRunner(t, d, desktop.envID, http.StatusOK)
	var saved apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &saved)

	// Then the bot uses the desktop, Main still follows the bot and waits for nothing, the pinned
	// session keeps the laptop and its message, and Telegram got no reply or withdrawal notice.
	if saved.RunnerID != desktop.envID {
		t.Fatalf("saved bot runner %q, want %q", saved.RunnerID, desktop.envID)
	}
	type sessionState struct {
		RunnerID string `json:"runnerId"`
		Busy     bool   `json:"busy"`
	}
	eventually(t, "Main idle and following the bot", func() (bool, any) {
		var info sessionState
		d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &info)
		return info.RunnerID == "" && !info.Busy, info
	})
	var kept sessionState
	d.must(t, http.MethodGet, pinnedPath, nil, &kept)
	if kept != (sessionState{RunnerID: laptop.envID, Busy: true}) {
		t.Fatalf("pinned session after the move: %+v", kept)
	}
	select {
	case m := <-f.sent:
		t.Fatalf("Telegram got a message after the withdrawal: %+v", m)
	default:
	}

	// When dex restarts, the laptop comes back, Telegram delivers the withdrawn update again, and
	// the owner sends new input on Telegram and the Web.
	desktop.disconnect()
	d.stop()
	f2 := newFakeTelegram(t)
	d2 := startTelegram(t, f2, dir, 42)
	d2.setModel(t, "bash")
	laptop.connect(d2)
	desktop.connect(d2)
	f2.message(1, 42, 7, telegramText)
	f2.message(2, 42, 7, "printf moved > moved.txt; cat moved.txt")

	// Then the withdrawn message does not run, and the new message runs on the desktop.
	for {
		text := f2.next(t).Text
		if strings.Contains(text, "telegram") {
			t.Fatalf("the peer received %q for the withdrawn message", text)
		}
		if text == "bash: moved" {
			break
		}
	}
	if got, err := os.ReadFile(filepath.Join(desktop.botWorkspace("default"), "moved.txt")); err != nil || string(got) != "moved" {
		t.Fatalf("new input on the desktop wrote %q (err %v)", got, err)
	}
	d2.send(t, main, "printf web-moved")
	d2.watch(t, main).until(t, "new Web input on Main", answered("bash: web-moved"))
	for _, id := range []string{webID, telegramID} {
		if status, reason, hasReply := receiptState(t, taskResultDB(t, dir), id); status != "unanswered" || reason != "withdrawn" || hasReply {
			t.Fatalf("receipt %s: %s %s has reply=%t", id, status, reason, hasReply)
		}
	}
	// And the pinned message reaches the laptop instead of being lost.
	eventually(t, "pinned message settled on the laptop", func() (bool, any) {
		var info sessionState
		d2.must(t, http.MethodGet, pinnedPath, nil, &info)
		return info.RunnerID == laptop.envID && !info.Busy, info
	})
}

// TestUserCannotRecoverInputThatTheSessionAccepted covers input that native execution has: a
// running message, and a queued message whose admission marker the control database refused.
// The marker is missing, so only native state shows that the message is not pending input.
func TestUserCannotRecoverInputThatTheSessionAccepted(t *testing.T) {
	t.Parallel()
	// Given a local session that runs a gated command, and a second message in the native queue
	// without its admission marker.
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
	ran := filepath.Join(t.TempDir(), "second-ran")
	secondText := fmt.Sprintf("touch '%s'; echo second", ran)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", session), map[string]string{"id": secondID, "text": secondText}, nil, http.StatusAccepted)
	w := d.watch(t, session)
	w.until(t, "second message in the native queue", queuedItem(secondID))
	var admitted sql.NullInt64
	if err := write.QueryRowContext(t.Context(), `SELECT admitted_at FROM submissions WHERE id = ?`, secondID).Scan(&admitted); err != nil || admitted.Valid {
		t.Fatalf("the admission marker must be missing: %v %v", admitted, err)
	}
	desktop := addMachine(t, d, "Desktop")

	// When the owner moves the bot.
	busy, raw := saveRunner(t, d, desktop.envID, http.StatusConflict)

	// Then both messages block as accepted input that a recovery cannot take, without their text.
	if busy.Count != 2 || len(busy.Blockers) != 2 {
		t.Fatalf("blockers: %s", raw)
	}
	for _, b := range busy.Blockers {
		if b.Kind != "native_input" || b.Withdrawable || b.SessionID != session || b.Source != "web" || (b.InputID != firstID && b.InputID != secondID) {
			t.Fatalf("blocker %+v, want accepted input that is not withdrawable: %s", b, raw)
		}
	}
	if strings.Contains(raw, "touch") || strings.Contains(raw, dir) {
		t.Fatalf("409 shows a command or a path: %s", raw)
	}

	// And another bot's path finds nothing, and the recovery refuses both messages and changes nothing.
	var other apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}, &other, http.StatusCreated)
	if status, body := d.call(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages/%s/withdraw?beforeAdmission=true", other.ID, session, secondID), nil); status != http.StatusNotFound || strings.Contains(body, "touch") {
		t.Fatalf("withdrawal through another bot: %d %s", status, body)
	}
	for _, id := range []string{secondID, firstID} {
		if status, body := d.call(t, http.MethodPost, recoveryPath(session, id), nil); status != http.StatusConflict || strings.Contains(body, "touch") {
			t.Fatalf("recovery of accepted input %s: %d %s", id, status, body)
		}
	}
	if status, _, _ := receiptState(t, write, secondID); status != "pending" {
		t.Fatalf("a refused recovery changed the receipt: %s", status)
	}

	// When the owner uses the existing withdrawal, then it takes the queued message as before.
	var out withdrawn
	d.must(t, http.MethodPost, withdrawPath(session, secondID), nil, &out)
	if out.ID != secondID || out.Text != secondText {
		t.Fatalf("withdrawal: %+v", out)
	}

	// And when the run ends, the move succeeds, and the withdrawn message never ran.
	run.open()
	w.until(t, "first answer", answered("bash: finished"))
	eventually(t, "the move after the run", func() (bool, any) {
		status, body := putRunner(t, d, desktop.envID)
		if status != http.StatusOK && status != http.StatusConflict {
			t.Fatalf("save runner: %d %s", status, body)
		}
		return status == http.StatusOK, body
	})
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the withdrawn message ran")
	}
}

// TestUserRecoveryWithdrawalLosesToAnAdmissionThatWon covers a recovery click after the Runner came
// back: admission crossed the native boundary first, and its marker write failed. The session gate
// orders the two, so exactly one outcome wins.
func TestUserRecoveryWithdrawalLosesToAnAdmissionThatWon(t *testing.T) {
	t.Parallel()
	// Given dex with an access token, and a session that selects an offline machine and waits
	// with a file for it, while the control database refuses the message's admission marker.
	dir := t.TempDir()
	const login = "test-admin"
	d := startDexWith(t, app.Config{DataDir: dir, Token: login})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.srv.Client().Jar = jar
	d.must(t, http.MethodPost, "/api/session", map[string]string{"token": login}, nil, http.StatusNoContent)
	d.setModel(t, "echo")
	m := enrollMachine(t, d)
	session := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", session)
	d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": m.envID}, nil)
	file := d.mustUpload(t, "note.txt", []byte("file"))
	id := uuid.NewV7().String()
	write := controlWriteDB(t, dir)
	execSQL(t, write, fmt.Sprintf(`CREATE TRIGGER block_marker BEFORE UPDATE OF admitted_at ON submissions WHEN OLD.id = '%s' BEGIN SELECT RAISE(FAIL, 'admission marker unavailable'); END`, id))
	d.must(t, http.MethodPost, path+"/messages", map[string]any{"id": id, "text": "once", "attachments": []string{file.ID}}, nil, http.StatusAccepted)

	// And a request without the login can neither read blockers nor withdraw.
	for _, r := range []struct{ method, path string }{{http.MethodGet, "/api/bots/default/runner/blockers"}, {http.MethodPost, recoveryPath(session, id)}} {
		req, err := http.NewRequestWithContext(t.Context(), r.method, d.srv.URL+r.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s without a login: %d", r.method, r.path, res.StatusCode)
		}
	}

	// When the machine connects, and admission reaches native execution before the recovery click.
	m.connect(d)
	w := d.watch(t, session)
	w.until(t, "the message in native execution", func(tr *transcript) bool {
		return slices.ContainsFunc(tr.items, func(it item) bool { return it.ID == id })
	})

	// Then the recovery refuses it and changes nothing, although the admission marker is missing.
	if status, _ := d.call(t, http.MethodPost, recoveryPath(session, id), nil); status != http.StatusConflict {
		t.Fatalf("recovery after admission: %d", status)
	}
	if status, reason, _ := receiptState(t, write, id); status != "pending" {
		t.Fatalf("a refused recovery settled the receipt: %s %s", status, reason)
	}

	// And when the marker can be written, the message has one outcome: its single answer.
	execSQL(t, write, `DROP TRIGGER block_marker`)
	eventually(t, "the receipt of the admitted message", func() (bool, any) {
		status, reason, _ := receiptState(t, write, id)
		return status == "done", status + " " + reason
	})
	w.until(t, "the answer", answeredWith("once"))
	answers := 0
	for _, it := range w.tr.items {
		if it.Kind == "assistant" && strings.Contains(it.Text, "once") {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("answers: %d, want 1: %+v", answers, w.tr.items)
	}
}

// TestUserSeesProcessesAndUnfinishedStopsBlockARunnerChange covers work that no withdrawal takes:
// a running Process, and a session Stop that settled its input before native cancellation ended.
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
	desktop := addMachine(t, d, "Desktop")

	// When the owner moves the bot.
	busy, raw := saveRunner(t, d, desktop.envID, http.StatusConflict)

	// Then the Process blocks by its ID and is not withdrawable, and the body has no command or path.
	if busy.Count != 1 || len(busy.Blockers) != 1 || busy.Blockers[0] != (runnerBlocker{Kind: "process", SessionID: session, ProcessID: info.ID}) {
		t.Fatalf("Process blocker: %s", raw)
	}
	if strings.Contains(raw, "sleep") || strings.Contains(raw, dir) {
		t.Fatalf("409 shows a command or a path: %s", raw)
	}

	// When the owner stops the session, and native cancellation cannot record its end yet.
	execSQL(t, write, `CREATE TRIGGER hold_abort BEFORE UPDATE OF abort_pending ON sessions WHEN OLD.abort_pending = 1 AND NEW.abort_pending = 0 BEGIN SELECT RAISE(FAIL, 'native stop not recorded'); END`)
	d.call(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", session), nil)
	waitBgState(t, conn, info.ID, "stopped")

	// Then the Stop still blocks the move, although no input or Process is left.
	busy, raw = saveRunner(t, d, desktop.envID, http.StatusConflict)
	if busy.Count != 1 || len(busy.Blockers) != 1 || busy.Blockers[0] != (runnerBlocker{Kind: "stopping", SessionID: session}) {
		t.Fatalf("Stop blocker: %s", raw)
	}

	// When native cancellation records its end, then the move succeeds.
	execSQL(t, write, `DROP TRIGGER hold_abort`)
	eventually(t, "the move after the Stop", func() (bool, any) {
		status, body := putRunner(t, d, desktop.envID)
		if status != http.StatusOK && status != http.StatusConflict {
			t.Fatalf("save runner: %d %s", status, body)
		}
		return status == http.StatusOK, body
	})
}
