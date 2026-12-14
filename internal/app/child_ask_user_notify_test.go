package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func setBotSessionModel(t *testing.T, d *dex, botID string, sessionID int64, modelID string) {
	t.Helper()
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/%s/sessions/%d/settings", botID, sessionID),
		map[string]string{"provider": "faux", "modelId": modelID, "thinkingLevel": "off"}, nil)
}

func sessionQuestionForBot(t *testing.T, d *dex, botID string, sessionID int64) *questionView {
	t.Helper()
	var c struct {
		Question *questionView `json:"question"`
	}
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/%s/sessions/%d", botID, sessionID), nil, &c)
	return c.Question
}

func awaitBotQuestion(t *testing.T, d *dex, botID string, sessionID int64, status string) *questionView {
	t.Helper()
	var q *questionView
	eventually(t, "bot question "+status, func() (bool, any) {
		q = sessionQuestionForBot(t, d, botID, sessionID)
		return q != nil && q.Status == status, q
	})
	return q
}

func awaitBotNoQuestion(t *testing.T, d *dex, botID string, sessionID int64) {
	t.Helper()
	eventually(t, "bot no question", func() (bool, any) {
		q := sessionQuestionForBot(t, d, botID, sessionID)
		return q == nil, q
	})
}

func awaitChildSessionByTitle(t *testing.T, conn *sql.DB, parentID int64, title string) int64 {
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

func feishuReplyMessage(t *testing.T, f *fakeFeishu, id, user, sessionType, text, parentID string) {
	t.Helper()
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"header": map[string]string{"event_type": "im.message.receive_v1"},
		"event": map[string]any{
			"sender": map[string]any{
				"sender_type": "user",
				"sender_id":   map[string]string{"open_id": user},
			},
			"message": map[string]string{
				"message_id":   id,
				"chat_type":    sessionType,
				"message_type": "text",
				"content":      string(content),
				"parent_id":    parentID,
			},
		},
	}
	b, err := json.Marshal(body)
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

func TestUserTelegramChildAskUserNotifiesAndRoutesAnswers(t *testing.T) {
	t.Parallel()
	// Given a Bot paired with Telegram whose Main session spawns a child that asks a question.
	f := newFakeTelegram(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: f.srv.URL})
	d.setModel(t, "spawn")
	d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	conn := sessionDB(t, d)

	// When the user triggers Child Alpha from Telegram and Child Alpha calls ask_user.
	spawnAlpha := childJSON(t, map[string]any{
		"tool":     "session_new",
		"title":    "Child Alpha",
		"message":  `ask_user {"question":"Deploy Alpha now?","options":["Yes Alpha","Hold Alpha"]}`,
		"provider": "faux",
		"modelId":  "tool",
	})
	f.message(1, 42, 42, spawnAlpha)
	qMsg := telegramNextContaining(t, f, "[Child Alpha] Deploy Alpha now?")
	mainID := d.mainSession(t)
	alphaID := awaitChildSessionByTitle(t, conn, mainID, "Child Alpha")
	alphaQ := d.awaitQuestion(t, alphaID, "open")

	// Then Telegram receives a single labeled question with buttons, and Main has 1 internal session-result.
	if !strings.Contains(qMsg.Text, "Reply to this message to answer") {
		t.Fatalf("expected quotable hint in child question, got %q", qMsg.Text)
	}
	btn := f.button(t, qMsg.ID, "Yes Alpha")
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND kind = 'question'`, alphaID); n != 1 {
		t.Fatalf("question outbox count = %d, want 1", n)
	}
	eventually(t, "one parent session-result", func() (bool, any) {
		n := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'child' AND result_child_id = ?`, mainID, alphaID)
		return n == 1, n
	})
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND kind = 'question'`, mainID); n != 0 {
		t.Fatalf("unexpected external question outbox on Main: %d", n)
	}

	// When the user clicks the button on Telegram, the answer routes to Child Alpha and resumes it.
	setBotSessionModel(t, d, "default", alphaID, "echo")
	f.callback(2, 42, 42, 0, qMsg.ID, btn)
	f.callbackResult(t)
	d.awaitNoQuestion(t, alphaID)
	if status := questionStatus(t, conn, alphaQ.ID); status != "consumed" {
		t.Fatalf("alpha question status = %q, want consumed", status)
	}
	replyMsg := telegramNextContaining(t, f, "echo: Answer to: Deploy Alpha now?")
	if !strings.Contains(replyMsg.Text, "Yes Alpha") {
		t.Fatalf("expected button answer in child reply, got %q", replyMsg.Text)
	}

	// When a second child (Child Beta) asks a question and the user quotes it on Telegram.
	spawnBeta := childJSON(t, map[string]any{
		"tool":     "session_new",
		"title":    "Child Beta",
		"message":  `ask_user {"question":"Ship Beta?","options":["Ship","Wait"]}`,
		"provider": "faux",
		"modelId":  "tool",
	})
	f.message(3, 42, 42, spawnBeta)
	betaMsg := telegramNextContaining(t, f, "[Child Beta] Ship Beta?")
	betaID := awaitChildSessionByTitle(t, conn, mainID, "Child Beta")
	betaQ := d.awaitQuestion(t, betaID, "open")
	setBotSessionModel(t, d, "default", betaID, "echo")
	f.reply(4, 42, 42, "Ship", betaMsg.ID)
	d.awaitNoQuestion(t, betaID)
	if status := questionStatus(t, conn, betaQ.ID); status != "consumed" {
		t.Fatalf("beta question status = %q, want consumed", status)
	}
	betaReply := telegramNextContaining(t, f, "echo: Answer to: Ship Beta?")
	if !strings.Contains(betaReply.Text, "Ship") {
		t.Fatalf("expected quoted answer in beta reply, got %q", betaReply.Text)
	}
}

func TestUserConcurrentChildrenAskUserRouteIndependentlyOnTelegram(t *testing.T) {
	t.Parallel()
	// Given a Bot paired with Telegram whose Main spawns Child A and Child B concurrently.
	f := newFakeTelegram(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: f.srv.URL})
	d.setModel(t, "spawn")
	d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	conn := sessionDB(t, d)

	f.message(1, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "title": "Child A",
		"message":  `ask_user {"question":"Question for A?","options":["Option A1","Option A2"]}`,
		"provider": "faux", "modelId": "tool",
	}))
	f.message(2, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "title": "Child B",
		"message":  `ask_user {"question":"Question for B?","options":["Option B1","Option B2"]}`,
		"provider": "faux", "modelId": "tool",
	}))

	// Collect both question messages from Telegram (order between concurrent children is non-deterministic).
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
			t.Fatalf("did not receive both child questions; msgA=%+v msgB=%+v", msgA, msgB)
		}
	}
	mainID := d.mainSession(t)
	childA := awaitChildSessionByTitle(t, conn, mainID, "Child A")
	childB := awaitChildSessionByTitle(t, conn, mainID, "Child B")
	qA := d.awaitQuestion(t, childA, "open")
	qB := d.awaitQuestion(t, childB, "open")

	// When the user answers Child B first via button, only Child B resolves; Child A stays open.
	setBotSessionModel(t, d, "default", childA, "echo")
	setBotSessionModel(t, d, "default", childB, "echo")
	f.callback(3, 42, 42, 0, msgB.ID, f.button(t, msgB.ID, "Option B2"))
	f.callbackResult(t)
	d.awaitNoQuestion(t, childB)
	if got := d.question(t, childA); got == nil || got.ID != qA.ID || got.Status != "open" {
		t.Fatalf("answering Child B affected Child A: %+v", got)
	}
	telegramNextContaining(t, f, "Option B2")

	// When the user then answers Child A via button, Child A resolves independently.
	f.callback(4, 42, 42, 0, msgA.ID, f.button(t, msgA.ID, "Option A1"))
	f.callbackResult(t)
	d.awaitNoQuestion(t, childA)
	telegramNextContaining(t, f, "Option A1")
	if questionStatus(t, conn, qA.ID) != "consumed" || questionStatus(t, conn, qB.ID) != "consumed" {
		t.Fatalf("unexpected statuses: A=%s B=%s", questionStatus(t, conn, qA.ID), questionStatus(t, conn, qB.ID))
	}
}

func TestUserFeishuChildAskUserNotifiesAndRoutesQuotedReply(t *testing.T) {
	t.Parallel()
	// Given a Bot paired with Feishu whose Main spawns a child asking a question.
	f := newFakeFeishu(t)
	d := startFeishu(t, f, t.TempDir())
	pairFeishu(t, d, f)
	d.setModel(t, "spawn")
	conn := sessionDB(t, d)

	// When the Feishu user starts a child that calls ask_user.
	f.text(t, "fs-spawn-1", "owner", "p2p", childJSON(t, map[string]any{
		"tool": "session_new", "title": "Feishu Worker",
		"message":  `ask_user {"question":"Confirm Feishu rollout?","options":["Proceed","Abort"]}`,
		"provider": "faux", "modelId": "tool",
	}))
	f.waitReply(t, "[Feishu Worker] Confirm Feishu rollout?")
	f.waitReply(t, "Reply to this message to answer")

	mainID := d.mainSession(t)
	childID := awaitChildSessionByTitle(t, conn, mainID, "Feishu Worker")
	q := d.awaitQuestion(t, childID, "open")

	// Find the remote message ID recorded for this question.
	var remoteID string
	eventually(t, "feishu question_messages row", func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT remote_id FROM question_messages WHERE bot_id = 'default' AND question_id = ?`, q.ID).Scan(&remoteID)
		return err == nil && remoteID != "", err
	})

	// When the Feishu user quotes that question message to answer.
	setBotSessionModel(t, d, "default", childID, "echo")
	feishuReplyMessage(t, f, "fs-ans-1", "owner", "p2p", "Proceed", remoteID)

	// Then the answer routes back to the child session and resumes it.
	d.awaitNoQuestion(t, childID)
	f.waitReply(t, "echo: Answer to: Confirm Feishu rollout?")
	f.waitReply(t, "Proceed")
	if status := questionStatus(t, conn, q.ID); status != "consumed" {
		t.Fatalf("question status = %q, want consumed", status)
	}
}

func TestUserCrossBotChildAskUserFullLifecycleOnTelegram(t *testing.T) {
	t.Parallel()
	// Given Bot A (default, paired Telegram) and Bot B (Coder, no Telegram).
	f := newFakeTelegram(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: f.srv.URL})
	d.setModel(t, "spawn")
	d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	coder := d.createCoder(t)
	conn := sessionDB(t, d)

	// When Bot A Main (initiated from Telegram) spawns a child on Bot B that asks Q1,
	// whose option triggers a second ask_user (Q2) on Bot B.
	q2ToolCall := `ask_user {"question":"Second cross-bot question?","options":["Ship final","Cancel final"]}`
	q1Args, err := json.Marshal(map[string]any{
		"question": "First cross-bot question?",
		"options":  []string{q2ToolCall, "Stop now"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.message(1, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "bot": coder.Name, "title": "Cross Worker",
		"message":  "ask_user " + string(q1Args),
		"provider": "faux", "modelId": "tool",
	}))
	q1Msg := telegramNextContaining(t, f, "[Cross Worker] First cross-bot question?")
	mainID := d.mainSession(t)
	childID := awaitChildSessionByTitle(t, conn, mainID, "Cross Worker")
	q1 := awaitBotQuestion(t, d, coder.ID, childID, "open")

	// Then Bot A's Telegram receives Q1 with label and buttons.
	btn1 := f.button(t, q1Msg.ID, q2ToolCall)

	// When the user clicks Q1's button on Bot A's Telegram, it routes to Bot B's child session,
	// which then asks Q2 and delivers Q2 through Bot A's Telegram.
	f.callback(2, 42, 42, 0, q1Msg.ID, btn1)
	f.callbackResult(t)
	eventually(t, "second question on cross-bot child", func() (bool, any) {
		q := sessionQuestionForBot(t, d, coder.ID, childID)
		return q != nil && q.ID != q1.ID && q.Status == "open", q
	})
	q2 := awaitBotQuestion(t, d, coder.ID, childID, "open")
	q2Msg := telegramNextContaining(t, f, "[Cross Worker] Second cross-bot question?")
	btn2 := f.button(t, q2Msg.ID, "Ship final")

	// When the user clicks Q2's button on Bot A's Telegram, Bot B's child answers normally
	// and the reply is delivered through Bot A's Telegram.
	setBotSessionModel(t, d, coder.ID, childID, "echo")
	f.callback(3, 42, 42, 0, q2Msg.ID, btn2)
	f.callbackResult(t)
	awaitBotNoQuestion(t, d, coder.ID, childID)
	finalMsg := telegramNextContaining(t, f, "echo: Answer to: Second cross-bot question?")
	if !strings.Contains(finalMsg.Text, "Ship final") {
		t.Fatalf("expected final cross-bot reply on Bot A Telegram, got %q", finalMsg.Text)
	}
	if questionStatus(t, conn, q1.ID) != "consumed" || questionStatus(t, conn, q2.ID) != "consumed" {
		t.Fatalf("cross-bot question statuses: q1=%s q2=%s", questionStatus(t, conn, q1.ID), questionStatus(t, conn, q2.ID))
	}
}

func TestUserChildAskUserChannelIsolationAndUnauthorizedAnswerRejection(t *testing.T) {
	t.Parallel()
	// Given a Bot paired with both Telegram (users 42 and 99) and Feishu.
	ft := newFakeTelegram(t)
	ff := newFakeFeishu(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: ft.srv.URL, FeishuAPIURL: ff.server.URL})
	d.setModel(t, "spawn")
	d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42, 99}}, nil)
	pairFeishu(t, d, ff)
	conn := sessionDB(t, d)

	// 1) Web-initiated child question (bound to a Task) must NOT leak to Telegram or Feishu,
	// must appear in /api/board/attention with taskKey, and must reject manual Telegram /answer.
	var createdTask struct {
		ID                   string `json:"id"`
		Key                  string `json:"key"`
		ResponsibleSessionID int64  `json:"responsibleSessionId"`
	}
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"title":         "Auth Migration",
		"assigneeBotId": "default",
		"status":        "in_progress",
	}, &createdTask, http.StatusCreated)
	setBotSessionModel(t, d, "default", createdTask.ResponsibleSessionID, "tool")
	d.send(t, createdTask.ResponsibleSessionID, `ask_user {"question":"Web task question?","options":["Yes","No"]}`)
	webTaskQ := d.awaitQuestion(t, createdTask.ResponsibleSessionID, "open")
	d.awaitIdle(t, createdTask.ResponsibleSessionID)

	var attention api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &attention)
	found := false
	for _, s := range attention.Sessions {
		if s.Id == createdTask.ResponsibleSessionID && s.Question != nil && s.Question.Id == webTaskQ.ID {
			if s.TaskKey == nil || *s.TaskKey != createdTask.Key {
				t.Fatalf("attention taskKey = %v, want %q", s.TaskKey, createdTask.Key)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("web task question %s not found in /api/board/attention: %+v", webTaskQ.ID, attention.Sessions)
	}
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND kind = 'question'`, createdTask.ResponsibleSessionID); n != 0 {
		t.Fatalf("web task question leaked to outbox: %d", n)
	}
	// Telegram user 42 manually tries /answer on the Web task question -> must be rejected.
	ft.message(1, 42, 42, "/answer "+webTaskQ.ID+" 0")
	telegramNextContaining(t, ft, "no longer open")
	if status := questionStatus(t, conn, webTaskQ.ID); status != "open" {
		t.Fatalf("web task question was closed by Telegram /answer: %s", status)
	}

	// 2) Telegram peer 42 starts a child -> only Telegram receives it (not Feishu),
	// and Telegram peer 99 CANNOT answer peer 42's child question via /answer.
	ft.message(2, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "title": "Peer42 Child",
		"message":  `ask_user {"question":"Peer 42 only?","options":["Allow","Deny"]}`,
		"provider": "faux", "modelId": "tool",
	}))
	telegramNextContaining(t, ft, "[Peer42 Child] Peer 42 only?")
	mainID := d.mainSession(t)
	peer42Child := awaitChildSessionByTitle(t, conn, mainID, "Peer42 Child")
	peer42Q := d.awaitQuestion(t, peer42Child, "open")

	// Assert Feishu never received peer 42's Telegram child question.
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE session_id = ? AND channel = 'feishu'`, peer42Child); n != 0 {
		t.Fatalf("Telegram child question leaked to Feishu: %d", n)
	}
	// Peer 99 tries /answer on peer 42's child question -> must be rejected.
	ft.message(3, 99, 99, "/answer "+peer42Q.ID+" 0")
	telegramNextContaining(t, ft, "no longer open")
	if status := questionStatus(t, conn, peer42Q.ID); status != "open" {
		t.Fatalf("peer 42 question was answered by peer 99: %s", status)
	}

	// 3) Feishu starts a child -> Telegram user 42 CANNOT answer Feishu's child question via /answer.
	ff.text(t, "fs-iso-1", "owner", "p2p", childJSON(t, map[string]any{
		"tool": "session_new", "title": "Feishu Iso",
		"message":  `ask_user {"question":"Feishu only?","options":["Yes","No"]}`,
		"provider": "faux", "modelId": "tool",
	}))
	ff.waitReply(t, "[Feishu Iso] Feishu only?")
	feishuChild := awaitChildSessionByTitle(t, conn, mainID, "Feishu Iso")
	feishuQ := d.awaitQuestion(t, feishuChild, "open")
	ft.message(4, 42, 42, "/answer "+feishuQ.ID+" 0")
	telegramNextContaining(t, ft, "no longer open")
	if status := questionStatus(t, conn, feishuQ.ID); status != "open" {
		t.Fatalf("Feishu child question was answered by Telegram: %s", status)
	}
}

func TestUserAnsweredOrStoppedChildQuestionSupersedesOutboxAndRejectsStaleButton(t *testing.T) {
	t.Parallel()
	// Given a Bot paired with Telegram whose delivery is temporarily failing so the question outbox
	// stays pending (and frozen on retry) while the user answers on Web or stops the child.
	f := newFakeTelegram(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: f.srv.URL})
	d.setModel(t, "spawn")
	d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	conn := sessionDB(t, d)

	// 1) Block Telegram sends after the spawn ack so the child's question outbox is frozen & pending.
	f.message(1, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "title": "Answered Before Send",
		"message":  `ask_user {"question":"Need answer before send?","options":["Web Yes","Web No"]}`,
		"provider": "faux", "modelId": "tool",
	}))
	q1Msg := telegramNextContaining(t, f, "[Answered Before Send] Need answer before send?")
	mainID := d.mainSession(t)
	child1 := awaitChildSessionByTitle(t, conn, mainID, "Answered Before Send")
	q1 := d.awaitQuestion(t, child1, "open")
	staleBtn := f.button(t, q1Msg.ID, "Web No")

	// Answer child1 from Web first.
	setBotSessionModel(t, d, "default", child1, "echo")
	d.answer(t, child1, q1.ID, "Web Yes", http.StatusAccepted)
	d.awaitNoQuestion(t, child1)

	// Clicking the stale Telegram button after closure must NOT land in child1 or Main.
	beforeMainSubs := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, mainID)
	beforeChildSubs := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, child1)
	f.callback(2, 42, 42, 0, q1Msg.ID, staleBtn)
	f.callbackResult(t)
	telegramNextContaining(t, f, "no longer open")
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, mainID); got != beforeMainSubs {
		t.Fatalf("stale button landed in Main: %d -> %d", beforeMainSubs, got)
	}
	if got := count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'user'`, child1); got != beforeChildSubs {
		t.Fatalf("stale button landed in child1: %d -> %d", beforeChildSubs, got)
	}

	// 2) Now fail Telegram sends before spawning so the child's question outbox freezes and stays pending, then Stop the child.
	f.failSend.Store(true)
	f.message(3, 42, 42, childJSON(t, map[string]any{
		"tool": "session_new", "title": "Stopped Before Send",
		"message":  `ask_user {"question":"Stop me before send?","options":["Go","Stop"]}`,
		"provider": "faux", "modelId": "tool",
	}))
	child2 := awaitChildSessionByTitle(t, conn, mainID, "Stopped Before Send")
	q2 := d.awaitQuestion(t, child2, "open")
	eventually(t, "pending question outbox", func() (bool, any) {
		var status string
		err := conn.QueryRowContext(t.Context(), `SELECT status FROM outbox_messages WHERE id = ?`, "question:"+q2.ID).Scan(&status)
		return err == nil && status == "pending", fmt.Sprintf("status=%q err=%v", status, err)
	})

	// Stop child2 via HTTP API -> pending question outbox must become superseded and never send after recovery.
	d.must(t, http.MethodPost, "/api/bots/default/sessions/"+strconv.FormatInt(child2, 10)+"/abort", nil, nil)
	d.awaitNoQuestion(t, child2)
	var outboxStatus string
	if err := conn.QueryRowContext(t.Context(), `SELECT status FROM outbox_messages WHERE id = ?`, "question:"+q2.ID).Scan(&outboxStatus); err != nil {
		t.Fatal(err)
	}
	if outboxStatus != "superseded" {
		t.Fatalf("stopped child question outbox status = %q, want superseded", outboxStatus)
	}
	f.failSend.Store(false)
	telegramNextContaining(t, f, "spawn:")
	if err := conn.QueryRowContext(t.Context(), `SELECT status FROM outbox_messages WHERE id = ?`, "question:"+q2.ID).Scan(&outboxStatus); err != nil {
		t.Fatal(err)
	}
	if outboxStatus != "superseded" {
		t.Fatalf("stopped child question outbox status after flush = %q, want superseded", outboxStatus)
	}
}
