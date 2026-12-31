package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

func startTelegramSpawn(t *testing.T, allowed ...int64) (*fakeTelegram, *dex, *sql.DB) {
	t.Helper()
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), allowed...)
	d.setModel(t, "spawn")
	return f, d, sessionDB(t, d)
}

func spawnAskChild(t *testing.T, bot, title, question string, options ...string) string {
	t.Helper()
	args, err := json.Marshal(map[string]any{"question": question, "options": options})
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"tool": "session_new", "title": title,
		"message": "ask_user " + string(args), "provider": "faux", "modelId": "tool",
	}
	if bot != "" {
		payload["bot"] = bot
	}
	return childJSON(t, payload)
}

func setBotSessionModel(t *testing.T, d *dex, botID string, sessionID int64, modelID string) {
	t.Helper()
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/%s/sessions/%d/settings", botID, sessionID),
		map[string]string{"provider": "faux", "modelId": modelID, "thinkingLevel": "off"}, nil)
}

func awaitBotQuestionState(t *testing.T, d *dex, botID string, sessionID int64, wantStatus string) *questionView {
	t.Helper()
	var q *questionView
	eventually(t, "bot question "+wantStatus, func() (bool, any) {
		var c struct {
			Question *questionView `json:"question"`
		}
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/%s/sessions/%d", botID, sessionID), nil, &c)
		q = c.Question
		if wantStatus == "" {
			return q == nil, q
		}
		return q != nil && q.Status == wantStatus, q
	})
	return q
}

func awaitChildByTitle(t *testing.T, conn *sql.DB, parentID int64, title string) int64 {
	t.Helper()
	var id int64
	eventually(t, "child session "+title, func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT id FROM sessions WHERE parent_id = ? AND title = ? ORDER BY id DESC LIMIT 1`, parentID, title).Scan(&id)
		return err == nil && id > 0, err
	})
	return id
}

func telegramNextContaining(t *testing.T, f *fakeTelegram, want string) sentMessage {
	t.Helper()
	deadline := time.After(15 * time.Second)
	var seen []string
	for {
		select {
		case msg := <-f.sent:
			seen = append(seen, msg.Text)
			if strings.Contains(msg.Text, want) {
				return msg
			}
		case <-deadline:
			t.Fatalf("no Telegram message containing %q; saw %q", want, seen)
		}
	}
}

func feishuReplyMessage(t *testing.T, f *fakeFeishu, id, user, text, parentID string) {
	t.Helper()
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{
		"header": map[string]string{"event_type": "im.message.receive_v1"},
		"event": map[string]any{
			"sender":  map[string]any{"sender_type": "user", "sender_id": map[string]string{"open_id": user}},
			"message": map[string]string{"message_id": id, "chat_type": "p2p", "message_type": "text", "content": string(content), "parent_id": parentID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.events <- b
	select {
	case <-f.ack:
	case <-time.After(15 * time.Second):
		t.Fatal("Feishu quoted reply event was not admitted")
	}
}

func TestUserTelegramConcurrentChildrenAskUserRouteAnswers(t *testing.T) {
	t.Parallel()
	t.Run("original", func(t *testing.T) { checkConcurrentChildQuestions(t, false) })
	t.Run("returned", func(t *testing.T) { checkConcurrentChildQuestions(t, true) })
}

func checkConcurrentChildQuestions(t *testing.T, returned bool) {
	t.Helper()
	// Given a Telegram-paired Bot whose Main spawns two children concurrently.
	f, d, conn := startTelegramSpawn(t, 42)
	if returned {
		returnToBotMain(t, d)
	}
	f.message(1, 42, 42, spawnAskChild(t, "", "Child A", "Question for A?", "Option A1", "Option A2"))
	mainID := d.mainSession(t)
	childA := awaitChildByTitle(t, conn, mainID, "Child A")
	qA := d.awaitQuestion(t, childA, "open")
	f.message(2, 42, 42, spawnAskChild(t, "", "Child B", "Question for B?", "Option B1", "Option B2"))
	childB := awaitChildByTitle(t, conn, mainID, "Child B")
	qB := d.awaitQuestion(t, childB, "open")

	// Then both labeled questions arrive on Telegram with quotable hints and no question leaks to Main.
	var msgA, msgB sentMessage
	deadline := time.After(20 * time.Second)
	for msgA.ID == 0 || msgB.ID == 0 {
		select {
		case msg := <-f.sent:
			if strings.Contains(msg.Text, "[Child A] Question for A?") {
				msgA = msg
			}
			if strings.Contains(msg.Text, "[Child B] Question for B?") {
				msgB = msg
			}
		case <-deadline:
			t.Fatalf("missing child questions; msgA=%+v msgB=%+v", msgA, msgB)
		}
	}
	if !strings.Contains(msgA.Text, "Reply to this message to answer") {
		t.Fatalf("expected quotable hint, got %q", msgA.Text)
	}
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND kind = 'question'`, mainID); n != 0 {
		t.Fatalf("unexpected Main question outbox: %d", n)
	}

	// When the user answers Child B via inline button, only Child B resolves while Child A stays open.
	setBotSessionModel(t, d, "default", childA, "echo")
	setBotSessionModel(t, d, "default", childB, "echo")
	f.callback(3, 42, 42, 0, msgB.ID, f.button(t, msgB.ID, "Option B2"))
	f.callbackResult(t)
	d.awaitNoQuestion(t, childB)
	if got := d.question(t, childA); got == nil || got.ID != qA.ID || got.Status != "open" {
		t.Fatalf("answering Child B affected Child A: %+v", got)
	}
	telegramNextContaining(t, f, "Option B2")

	// When the user answers Child A via quoted reply, Child A resolves independently.
	f.reply(4, 42, 42, "Option A1", msgA.ID)
	d.awaitNoQuestion(t, childA)
	telegramNextContaining(t, f, "Option A1")
	if questionStatus(t, conn, qA.ID) != "consumed" || questionStatus(t, conn, qB.ID) != "consumed" {
		t.Fatalf("unexpected statuses: A=%s B=%s", questionStatus(t, conn, qA.ID), questionStatus(t, conn, qB.ID))
	}
}

func TestUserCrossBotChildAskUserRoutesThroughRootTelegram(t *testing.T) {
	t.Parallel()
	t.Run("original", func(t *testing.T) { checkCrossBotChildQuestions(t, false) })
	t.Run("returned", func(t *testing.T) { checkCrossBotChildQuestions(t, true) })
}

func checkCrossBotChildQuestions(t *testing.T, returned bool) {
	t.Helper()
	// Given Bot A (paired Telegram) and Bot B (Coder, no Telegram).
	f, d, conn := startTelegramSpawn(t, 42)
	if returned {
		returnToBotMain(t, d)
	}
	coder := d.createCoder(t)

	// When Bot A Main spawns a child on Bot B whose Q1 option triggers a follow-up Q2.
	q2ToolCall := `ask_user {"question":"Second cross-bot question?","options":["Ship final","Cancel final"]}`
	f.message(1, 42, 42, spawnAskChild(t, coder.Name, "Cross Worker", "First cross-bot question?", q2ToolCall, "Stop now"))
	q1Msg := telegramNextContaining(t, f, "[Cross Worker] First cross-bot question?")
	childID := awaitChildByTitle(t, conn, d.mainSession(t), "Cross Worker")
	q1 := awaitBotQuestionState(t, d, coder.ID, childID, "open")
	answer := func(update int64, msg sentMessage, question, option string) {
		t.Helper()
		// The fake exposes the message before its HTTP response binds the buttons.
		eventually(t, "Telegram question receipt", func() (bool, any) {
			n := count(t, conn, "SELECT count(*) FROM question_messages WHERE question_id=? AND remote_id=?", question, fmt.Sprint(msg.ID))
			return n == 1, n
		})
		f.callback(update, 42, 42, 0, msg.ID, f.button(t, msg.ID, option))
		if got := f.callbackResult(t); got.Text != "Accepted." {
			t.Fatalf("question %s callback: %s", question, got.Text)
		}
	}

	// Clicking Q1 routes to Bot B's child, which asks Q2 and delivers Q2 through Bot A's Telegram.
	answer(2, q1Msg, q1.ID, q2ToolCall)
	q2Msg := telegramNextContaining(t, f, "[Cross Worker] Second cross-bot question?")
	q2 := awaitBotQuestionState(t, d, coder.ID, childID, "open")

	// Clicking Q2 resolves Bot B's child and delivers the final reply through Bot A's Telegram.
	setBotSessionModel(t, d, coder.ID, childID, "echo")
	answer(3, q2Msg, q2.ID, "Ship final")
	awaitBotQuestionState(t, d, coder.ID, childID, "")
	if finalMsg := telegramNextContaining(t, f, "echo: Answer to: Second cross-bot question?"); !strings.Contains(finalMsg.Text, "Ship final") {
		t.Fatalf("expected final cross-bot reply, got %q", finalMsg.Text)
	}
	if questionStatus(t, conn, q1.ID) != "consumed" || questionStatus(t, conn, q2.ID) != "consumed" {
		t.Fatalf("cross-bot statuses: q1=%s q2=%s", questionStatus(t, conn, q1.ID), questionStatus(t, conn, q2.ID))
	}
}

func TestUserChildAskUserChannelIsolationAndFeishuReply(t *testing.T) {
	t.Parallel()
	// Given a Bot paired with Telegram (users 42 and 99) and Feishu.
	ft, ff := newFakeTelegram(t), newFakeFeishu(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: ft.srv.URL, FeishuAPIURL: ff.server.URL})
	d.setModel(t, "spawn")
	d.must(t, http.MethodPut, d.channel(t, "default", "telegram")+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42, 99}}, nil)
	pairFeishu(t, d, ff)
	conn := sessionDB(t, d)

	// 1) Web task question exposes taskKey/taskTitle on /api/board/attention, never leaks to channels, and rejects Telegram /answer.
	var task struct {
		Key                  string `json:"key"`
		ResponsibleSessionID int64  `json:"responsibleSessionId"`
	}
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{"title": "Auth Migration", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	setBotSessionModel(t, d, "default", task.ResponsibleSessionID, "tool")
	d.send(t, task.ResponsibleSessionID, `ask_user {"question":"Web task question?","options":["Yes","No"]}`)
	webQ := d.awaitQuestion(t, task.ResponsibleSessionID, "open")
	d.awaitIdle(t, task.ResponsibleSessionID)

	var attention api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &attention)
	matched := false
	for _, s := range attention.Sessions {
		if s.Id == task.ResponsibleSessionID && s.Question != nil && s.Question.Id == webQ.ID {
			if s.TaskKey == nil || *s.TaskKey != task.Key || s.TaskTitle == nil || *s.TaskTitle != "Auth Migration" {
				t.Fatalf("unexpected task metadata: key=%v title=%v", s.TaskKey, s.TaskTitle)
			}
			matched = true
		}
	}
	if !matched || count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND kind = 'question'`, task.ResponsibleSessionID) != 0 {
		t.Fatalf("web task question attention=%t or leaked to outbox", matched)
	}
	ft.message(1, 42, 42, "/answer "+webQ.ID+" 0")
	telegramNextContaining(t, ft, "no longer open")

	// 2) Telegram peer 42 child does not leak to Feishu and rejects peer 99 /answer.
	ft.message(2, 42, 42, spawnAskChild(t, "", "Peer42 Child", "Peer 42 only?", "Allow", "Deny"))
	telegramNextContaining(t, ft, "[Peer42 Child] Peer 42 only?")
	mainID := d.mainSession(t)
	peer42Child := awaitChildByTitle(t, conn, mainID, "Peer42 Child")
	peer42Q := d.awaitQuestion(t, peer42Child, "open")
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND channel = 'feishu'`, peer42Child); n != 0 {
		t.Fatalf("Telegram child question leaked to Feishu: %d", n)
	}
	ft.message(3, 99, 99, "/answer "+peer42Q.ID+" 0")
	telegramNextContaining(t, ft, "no longer open")

	// 3) Feishu child rejects Telegram /answer, then routes Feishu quoted reply back to the child.
	ff.text(t, "fs-1", "owner", "p2p", spawnAskChild(t, "", "Feishu Worker", "Confirm Feishu rollout?", "Proceed", "Abort"))
	ff.waitReply(t, "[Feishu Worker] Confirm Feishu rollout?")
	feishuChild := awaitChildByTitle(t, conn, mainID, "Feishu Worker")
	feishuQ := d.awaitQuestion(t, feishuChild, "open")
	ft.message(4, 42, 42, "/answer "+feishuQ.ID+" 0")
	telegramNextContaining(t, ft, "no longer open")
	if questionStatus(t, conn, webQ.ID) != "open" || questionStatus(t, conn, peer42Q.ID) != "open" || questionStatus(t, conn, feishuQ.ID) != "open" {
		t.Fatalf("unauthorized /answer closed a question")
	}

	var remoteID string
	eventually(t, "feishu question_messages row", func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT remote_id FROM question_messages WHERE channel_id IN (SELECT id FROM channel_destinations WHERE bot_id='default') AND question_id = ?`, feishuQ.ID).Scan(&remoteID)
		return err == nil && remoteID != "", err
	})
	setBotSessionModel(t, d, "default", feishuChild, "echo")
	feishuReplyMessage(t, ff, "fs-ans-1", "owner", "Proceed", remoteID)
	d.awaitNoQuestion(t, feishuChild)
	ff.waitReply(t, "echo: Answer to: Confirm Feishu rollout?")
	if status := questionStatus(t, conn, feishuQ.ID); status != "consumed" {
		t.Fatalf("feishu question status = %q, want consumed", status)
	}
}

func TestUserClosedChildQuestionSupersedesOutboxAndRejectsStaleButton(t *testing.T) {
	t.Parallel()
	// Given a Telegram-paired Bot whose child asks a question and is answered on Web first.
	f, d, conn := startTelegramSpawn(t, 42)
	f.message(1, 42, 42, spawnAskChild(t, "", "Web Answered", "Need answer?", "Web Yes", "Web No"))
	q1Msg := telegramNextContaining(t, f, "[Web Answered] Need answer?")
	mainID := d.mainSession(t)
	child1 := awaitChildByTitle(t, conn, mainID, "Web Answered")
	q1 := d.awaitQuestion(t, child1, "open")
	staleBtn := f.button(t, q1Msg.ID, "Web No")

	setBotSessionModel(t, d, "default", child1, "echo")
	d.answer(t, child1, q1.ID, "Web Yes", http.StatusAccepted)
	d.awaitNoQuestion(t, child1)

	// Clicking the stale Telegram button rejects cleanly without adding submissions to Main or child1.
	beforeMain := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, mainID)
	beforeChild := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, child1)
	f.callback(2, 42, 42, 0, q1Msg.ID, staleBtn)
	f.callbackResult(t)
	telegramNextContaining(t, f, "no longer open")
	if count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, mainID) != beforeMain ||
		count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, child1) != beforeChild {
		t.Fatal("stale button created a submission")
	}

	// When sends are temporarily failing, stopping or clearing a child supersedes its pending question outbox.
	f.failSend.Store(true)
	f.message(3, 42, 42, spawnAskChild(t, "", "Stopped Child", "Stop me?", "Go", "Stop"))
	stoppedID := awaitChildByTitle(t, conn, mainID, "Stopped Child")
	qStop := d.awaitQuestion(t, stoppedID, "open")
	f.message(4, 42, 42, spawnAskChild(t, "", "Cleared Child", "Clear me?", "Go", "Clear"))
	clearedID := awaitChildByTitle(t, conn, mainID, "Cleared Child")
	qClear := d.awaitQuestion(t, clearedID, "open")
	d.awaitIdle(t, clearedID)
	for _, qID := range []string{qStop.ID, qClear.ID} {
		eventually(t, "pending question outbox "+qID, func() (bool, any) {
			var status string
			err := conn.QueryRowContext(t.Context(), `SELECT status FROM outbox_messages WHERE id = ?`, "question:"+qID).Scan(&status)
			return err == nil && status == "pending", fmt.Sprintf("status=%q err=%v", status, err)
		})
	}

	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", stoppedID), nil, nil)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/clear", clearedID), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	d.awaitNoQuestion(t, stoppedID)
	d.awaitNoQuestion(t, clearedID)

	f.failSend.Store(false)
	telegramNextContaining(t, f, "spawn:")
	for _, qID := range []string{qStop.ID, qClear.ID} {
		var status string
		if err := conn.QueryRowContext(t.Context(), `SELECT status FROM outbox_messages WHERE id = ?`, "question:"+qID).Scan(&status); err != nil || status != "superseded" {
			t.Fatalf("question %s outbox status = %q (err=%v), want superseded", qID, status, err)
		}
	}
}

func returnToBotMain(t *testing.T, d *dex) {
	t.Helper()
	var p struct {
		MainSessionID int64 `json:"mainSessionId"`
	}
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	for _, id := range []int64{p.MainSessionID, d.mainSession(t)} {
		switchChannel(t, d, d.channel(t, "default", "telegram"), id, 204)
	}
}

func TestUserResumesTelegramWorkflowAfterReturningToBotMain(t *testing.T) {
	t.Parallel()
	// Given a child started by this sender after the channel returned to Bot Main.
	f, d, conn := startTelegramSpawn(t, 42)
	returnToBotMain(t, d)
	f.message(1, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "title": "Writer", "message": "Draft", "provider": "faux", "modelId": "echo",
	}))
	d.awaitIdle(t, awaitChildByTitle(t, conn, d.mainSession(t), "Writer"))

	// When the sender selects the child from the workflow menu.
	f.message(2, 42, 42, "/workflows")
	menu := telegramNextContaining(t, f, "Saved child workflows")
	f.callback(3, 42, 42, 0, menu.ID, f.button(t, menu.ID, "Resume Writer"))

	// Then the same sender can resume the saved workflow.
	telegramNextContaining(t, f, "Saved child workflow queued")
}

func TestUserCannotAnswerOldChildAfterReturningToBotMain(t *testing.T) {
	t.Parallel()
	f, d, conn := startTelegramSpawn(t, 42)
	f.message(1, 42, 42, spawnAskChild(t, "", "Old child", "Old question?", "Accept", "Reject"))
	msg := telegramNextContaining(t, f, "Old question?")
	child := awaitChildByTitle(t, conn, d.mainSession(t), "Old child")
	switchChannel(t, d, d.channel(t, "default", "telegram"), child, 400)
	q := d.awaitQuestion(t, child, "open")
	button := f.button(t, msg.ID, "Accept")
	returnToBotMain(t, d)
	f.callback(2, 42, 42, 0, msg.ID, button)
	if got := f.callbackResult(t); got.Text == "Accepted." {
		t.Fatal("old child accepted")
	}
	if status := questionStatus(t, conn, q.ID); status == "consumed" || status == "answered" {
		t.Fatal(status)
	}
}
