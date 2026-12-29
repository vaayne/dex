package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/dbtest"
)

type botQuestion struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Status  string   `json:"status"`
	Action  string   `json:"action"`
}

func (d *dex) createCoder(t *testing.T) apiBot {
	t.Helper()
	var a apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Coder", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}, &a, http.StatusCreated)
	return a
}

func (d *dex) botNames(t *testing.T) []string {
	t.Helper()
	var list struct {
		Bots []apiBot `json:"bots"`
	}
	d.must(t, http.MethodGet, "/api/bots", nil, &list)
	names := make([]string, len(list.Bots))
	for i, a := range list.Bots {
		names[i] = a.Name
	}
	return names
}

// askDelete makes the default bot call bot_delete in a new Session, and returns the open question.
func askDelete(t *testing.T, d *dex, bot string) (int64, botQuestion) {
	t.Helper()
	d.setModel(t, "tool")
	sessionID := d.newSessionWithMessage(t, "bot_delete "+taskJSON(t, map[string]string{"bot": bot, "reason": "Not used any more"}))
	var q botQuestion
	eventually(t, "delete question", func() (bool, any) {
		var c struct {
			Question *botQuestion `json:"question"`
		}
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", sessionID), nil, &c)
		if c.Question != nil {
			q = *c.Question
		}
		return c.Question != nil && c.Question.Status == "open", c.Question
	})
	d.awaitIdle(t, sessionID)
	return sessionID, q
}

func waitSignal(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatalf("timeout: %s", what)
	}
}

// deleteCoder deletes the Bot "Coder" the way the owner does: the default bot asks with
// bot_delete, and the owner approves in the web card.
func deleteCoder(t *testing.T, d *dex) {
	t.Helper()
	sessionID, q := askDelete(t, d, "Coder")
	d.setModel(t, "echo")
	d.answer(t, sessionID, q.ID, "Delete Coder", http.StatusAccepted)
	d.watch(t, sessionID).until(t, "approval reaches the model", answeredWith(`is permanently deleted; private resource cleanup is running.`))
}

func questionOutcome(t *testing.T, conn *sql.DB, id string) string {
	t.Helper()
	var outcome sql.NullString
	if err := conn.QueryRowContext(t.Context(), "SELECT outcome FROM questions WHERE id = ?", id).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	return outcome.String
}

func count(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUserPermanentlyDeletesBotAndStopsChannelWithApproval(t *testing.T) {
	t.Parallel()
	// Given a bot with a Telegram channel, a session history, and an automation that is due later.
	f := newFakeTelegram(t)
	f.pollStarted = make(chan struct{}, 4)
	f.pollCanceled = make(chan struct{}, 4)
	release := make(chan struct{})
	f.pollRelease = release
	t.Cleanup(func() { close(release) })
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, TelegramAPIURL: f.srv.URL, AutomationCheck: 100 * time.Millisecond})
	conn := sessionDB(t, d)
	bot := d.createCoder(t)
	d.must(t, http.MethodPut, "/api/bots/"+bot.ID+"/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	waitSignal(t, f.pollStarted, "Telegram polling starts")
	var history sessionInfo
	d.must(t, http.MethodPost, "/api/bots/"+bot.ID+"/sessions", nil, &history, http.StatusCreated)
	var auto automationInfo
	d.must(t, http.MethodPost, "/api/bots/"+bot.ID+"/automations", map[string]any{
		"name": "Nightly", "prompt": "summarize", "timeZone": "UTC", "session": "new", "enabled": true,
		"schedule": map[string]any{"kind": "once", "at": time.Now().Add(time.Hour).UnixMilli()},
	}, &auto, http.StatusCreated)
	historyBefore := count(t, conn, "SELECT count(*) FROM sessions WHERE bot_id = ?", bot.ID)
	if historyBefore == 0 {
		t.Fatal("the bot has no conversation")
	}

	// When the default bot asks to delete it, the card shows the action and nothing is deleted.
	sessionID, q := askDelete(t, d, "coder")
	if q.Action != "delete" || len(q.Options) != 2 || q.Options[0] != "Delete Coder" || !strings.Contains(q.Text, "Not used any more") {
		t.Fatalf("question: %+v", q)
	}
	if !slices.Equal(d.botNames(t), []string{"Dex", "Coder"}) {
		t.Fatalf("bots before approval: %v", d.botNames(t))
	}

	// And the owner approves in the web card.
	d.setModel(t, "echo")
	d.answer(t, sessionID, q.ID, "Delete Coder", http.StatusAccepted)
	d.watch(t, sessionID).until(t, "approval reaches the model", answeredWith(`is permanently deleted; private resource cleanup is running.`))

	// Then the Bot leaves the list, its channel stops, and its private rows are reclaimed.
	if got := d.botNames(t); !slices.Equal(got, []string{"Dex"}) {
		t.Fatalf("bots after approval: %v", got)
	}
	waitSignal(t, f.pollCanceled, "Telegram polling stops")
	if got := questionOutcome(t, conn, q.ID); !strings.Contains(got, "permanently deleted") {
		t.Fatalf("outcome: %q", got)
	}
	status, _ := d.call(t, http.MethodGet, "/api/bots/"+bot.ID, nil)
	if status != http.StatusNotFound {
		t.Fatalf("deleted Bot GET = %d", status)
	}
	if n := count(t, conn, "SELECT count(*) FROM sessions WHERE bot_id = ?", bot.ID); n != 0 {
		t.Fatalf("deleted Bot Sessions: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM automations WHERE id = ?", auto.ID); n != 0 {
		t.Fatalf("deleted Bot Automations: %d", n)
	}
	eventually(t, "cleanup receipt is cleared", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM bot_deletions WHERE bot_id = ?", bot.ID)
		return n == 0, n
	})
}

func TestOwnerManagesBotsThroughSession(t *testing.T) {
	t.Parallel()
	// Given a Session with the default bot.
	d := startDex(t, t.TempDir(), "")
	session := d.newSession(t).ID
	// When the owner asks the bot to create and change a bot, then the changes follow the web checks.
	got := taskTool(t, d, session, "bot_create", map[string]string{"name": "Writer", "provider": "faux", "modelId": "echo", "instructions": "Write.\nBe short.", "avatar": "bloub:plush:spark:red"})
	if !strings.Contains(got, `"name":"Writer"`) || !strings.Contains(got, `"avatar":"bloub:plush:spark:red"`) {
		t.Fatalf("create: %s", got)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &created); err != nil || created.ID == "" {
		t.Fatalf("parse bot_create: %v %s", err, got)
	}
	if got := taskTool(t, d, session, "bot_create", map[string]string{"name": "Bad", "provider": "missing", "modelId": "echo"}); strings.Contains(got, `"name":"Bad"`) {
		t.Fatalf("an invalid provider was accepted: %s", got)
	}
	if got := taskTool(t, d, session, "bot_update", map[string]string{"bot": "writer", "thinkingLevel": "high", "avatar": ""}); !strings.Contains(got, `"thinkingLevel":"high"`) || !strings.Contains(got, `"name":"Writer"`) || !strings.Contains(got, `"avatar":""`) || !strings.Contains(got, `Write.\nBe short.`) {
		t.Fatalf("update omitting instructions: %s", got)
	}
	if got := taskTool(t, d, session, "bot_get", map[string]string{"bot": "Writer"}); !strings.Contains(got, "Write.") || !strings.Contains(got, "Be short.") || strings.Contains(got, "mainInstructions") || strings.Contains(got, "workInstructions") {
		t.Fatalf("get: %s", got)
	}
	if got := taskTool(t, d, session, "bot_update", map[string]string{"bot": "writer", "instructions": ""}); !strings.Contains(got, `"instructions":""`) {
		t.Fatalf("clear instructions via bot_update: %s", got)
	}
	if got := taskTool(t, d, session, "bot_get", map[string]string{"bot": "Writer"}); !strings.Contains(got, `"instructions":""`) {
		t.Fatalf("get after clear: %s", got)
	}
	if got := taskTool(t, d, session, "bot_update", map[string]string{"bot": "writer", "instructions": "Write.\nBe short."}); !strings.Contains(got, `Write.\nBe short.`) {
		t.Fatalf("restore instructions via bot_update: %s", got)
	}
	// A bot whose Main runs bash counts one runningSession in bot_list.
	if update := taskTool(t, d, session, "bot_update", map[string]string{"bot": created.ID, "provider": "faux", "modelId": "bash"}); !strings.Contains(update, `"modelId":"bash"`) {
		t.Fatalf("update model: %s", update)
	}
	var writerMain sessionInfo
	d.must(t, http.MethodGet, "/api/bots/"+created.ID+"/sessions/main", nil, &writerMain)
	gate := t.TempDir()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", created.ID, writerMain.ID),
		map[string]string{"id": uuid.NewString(), "text": taskGate(t, gate, "main")}, nil, http.StatusAccepted)
	waitTaskFile(t, filepath.Join(gate, "main.output"))
	got = taskTool(t, d, session, "bot_list", map[string]string{})
	if err := os.WriteFile(filepath.Join(gate, "main.gate"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"name":"Writer"`) || !strings.Contains(got, `"instructions":"Write."`) || strings.Contains(got, "Be short.") || strings.Contains(got, "mainInstructions") || strings.Contains(got, "workInstructions") {
		t.Fatalf("list: %s", got)
	}
	var list struct {
		Bots []struct {
			ID      string `json:"id"`
			Running *int64 `json:"runningSessions"`
		} `json:"bots"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &list); err != nil {
		t.Fatalf("parse bot_list: %v %s", err, got)
	}
	counts := map[string]int64{}
	for _, b := range list.Bots {
		if b.Running != nil {
			counts[b.ID] = *b.Running
		}
	}
	if counts[created.ID] != 1 {
		t.Fatalf("bot_list reports %d running sessions for writer (%s): %s", counts[created.ID], created.ID, got)
	}
	if names := d.botNames(t); !slices.Equal(names, []string{"Dex", "Writer"}) {
		t.Fatalf("bots: %v", names)
	}
	// A new bot copies the default workdir, and bot_update moves the workdir to a Runner.
	var runner apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]string{"name": "Machine", "kind": "runner"}, &runner, http.StatusCreated)
	got = taskTool(t, d, session, "bot_create", map[string]string{"name": "Remote writer"})
	var remote struct {
		Workdir botWorkdir `json:"workdir"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &remote); err != nil || remote.Workdir.RunnerID != "" {
		t.Fatalf("bot_create workdir: %s: %v", got, err)
	}
	got = taskTool(t, d, session, "bot_update", map[string]any{
		"bot": "Remote writer", "workdir": map[string]string{"runnerId": runner.ID, "path": ""},
	})
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &remote); err != nil || remote.Workdir.RunnerID != runner.ID {
		t.Fatalf("bot_update workdir: %s: %v", got, err)
	}
}

func TestUserStartupFinishesInterruptedBotDeletion(t *testing.T) {
	t.Parallel()
	// Given a Bot with private files and a durable deletion that has not run its cleanup.
	dir := t.TempDir()
	old := startDex(t, dir, "")
	bot := old.createCoder(t)
	home := filepath.Join(dir, "agents", bot.ID)
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "private.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	dbConn := sessionDB(t, old)
	if err := dbtest.DeleteBot(t.Context(), dbConn, bot.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, dbConn, `SELECT count(*) FROM bot_deletions WHERE bot_id = ?`, bot.ID); n != 1 {
		t.Fatalf("pending deletions before restart: %d", n)
	}
	old.stop()

	// When Dex starts again, it completes the pending cleanup without reopening the Bot.
	d := startDex(t, dir, "")
	d.must(t, http.MethodGet, "/api/bots/"+bot.ID, nil, nil, http.StatusNotFound)
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private home after startup: %v", err)
	}
	if n := count(t, sessionDB(t, d), `SELECT count(*) FROM bot_deletions WHERE bot_id = ?`, bot.ID); n != 0 {
		t.Fatalf("pending deletions after restart: %d", n)
	}
}
