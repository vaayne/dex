package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
)

func TestUserRejectsLateChannelCommands(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			// Given a switch away and back between the platform check and each receipt insert.
			e := newMainEntry(t, platform)
			main := e.d.mainSession(t)
			var p bot.Project
			e.d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
			conn := sessionDB(t, e.d)
			if _, err := conn.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER switch_before_receipt BEFORE INSERT ON channel_commands BEGIN
 UPDATE channels SET target_session_id=%[2]d,version=version+1 WHERE platform='%[1]s' AND address='default';
 UPDATE channels SET target_session_id=%[3]d,version=version+1 WHERE platform='%[1]s' AND address='default';
 END;`, platform, p.MainSessionID, main)); err != nil {
				t.Fatal(err)
			}
			// When a command arrives after the switch, its receipt ends without execution or a reply.
			for i, command := range []string{"/clear", "/stop", "/new"} {
				e.send(command)
				eventually(t, "terminal receipt", func() (bool, any) {
					n := count(t, conn, "SELECT count(*) FROM channel_commands WHERE completed=1")
					return n == i+1, n
				})
			}
			if count(t, conn, "SELECT count(*) FROM channel_commands WHERE answer<>'' OR delivered_at IS NULL OR received_at<>0") != 0 {
				t.Fatal("late command executed or still eligible for delivery")
			}
			if _, err := conn.ExecContext(t.Context(), "DROP TRIGGER switch_before_receipt"); err != nil {
				t.Fatal(err)
			}
			e.send("/clear")
			eventually(t, "fresh command succeeds", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM channel_commands WHERE answer<>'' AND delivered_at IS NOT NULL")
				return n == 1, n
			})
		})
	}
}

func TestUserAnswersNewWebQuestionAfterChannelReturn(t *testing.T) {
	t.Parallel()
	// Given a Telegram channel that returned from a project.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.setModel(t, "tool")
	main := d.mainSession(t)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	for _, id := range []int64{p.MainSessionID, main} {
		switchChannel(t, d, "/api/bots/default/channels", "telegram", id, 204)
	}
	// When the user requests the new Web question and presses a button.
	d.send(t, main, askJSON)
	q := d.awaitQuestion(t, main, "open")
	d.awaitIdle(t, main)
	f.message(1, 42, 42, "/question")
	sent := f.next(t)
	f.callback(2, 42, 42, 0, sent.ID, f.button(t, sent.ID, "Investigate only"))
	// Then the answer belongs to the Web question.
	if got := f.callbackResult(t); got.Text != "Accepted." {
		t.Fatal(got)
	}
	if count(t, sessionDB(t, d), "SELECT count(*) FROM questions WHERE id=? AND status IN ('answered','consumed')", q.ID) != 1 {
		t.Fatal("new Web question was not answered")
	}
}

func TestUserCannotReviveWebQuestionAfterChannelReturn(t *testing.T) {
	t.Parallel()
	// Given a Web question shown in Telegram before a transfer.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.setModel(t, "tool")
	main := d.mainSession(t)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	d.send(t, main, askJSON)
	q := d.awaitQuestion(t, main, "open")
	d.awaitIdle(t, main)
	f.message(1, 42, 42, "/question")
	sent := f.next(t)
	old := f.button(t, sent.ID, "Investigate only")
	// When the channel returns, the button and a new menu request both refer to an old question.
	for _, id := range []int64{p.MainSessionID, main} {
		switchChannel(t, d, "/api/bots/default/channels", "telegram", id, 204)
	}
	f.callback(2, 42, 42, 0, sent.ID, old)
	if result := f.callbackResult(t); result.Text == "Accepted." {
		t.Fatal(result)
	}
	f.message(3, 42, 42, "/question")
	if got := f.next(t); got.Text != "No open question in this conversation." {
		t.Fatal(got)
	}
	// Then only Web retains the original question.
	if count(t, sessionDB(t, d), "SELECT count(*) FROM questions WHERE id=? AND status='open'", q.ID) != 1 {
		t.Fatal("Web question was changed")
	}
}

func TestUserKeepsProjectNoticesAfterDeletingOriginalBot(t *testing.T) {
	t.Parallel()
	// Given a paired channel transferred from Coder to Atlas.
	f := newFakeTelegram(t)
	dir := t.TempDir()
	d := startDex(t, dir, f.srv.URL)
	d.setModel(t, "tool")
	host := d.createCoder(t)
	path := "/api/bots/" + host.ID + "/channels"
	d.must(t, "PUT", path+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	switchChannel(t, d, path, "telegram", p.MainSessionID, 204)
	f.message(1, 42, 42, `notify_user {"content":"ready"}`)
	if got := f.next(t); got.Text != "ready" {
		t.Fatal(got)
	}
	// When the owner deletes Coder and restarts.
	deleteCoder(t, d)
	d.stop()
	d = startDex(t, dir, f.srv.URL)
	d.setModel(t, "tool")
	conn := sessionDB(t, d)
	var work api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"projectId": p.ID, "title": "Check Atlas", "assigneeBotId": "default", "status": "in_progress"}, &work, 201)
	waitQuiet(t, conn)
	setBotSessionModel(t, d, "default", *work.ResponsibleSessionId, "tool")
	// Then the Web timeline and the current external channel both receive each notice.
	for _, c := range []botSession{{bot: "coordinator", id: p.MainSessionID}, {bot: "default", id: *work.ResponsibleSessionId}} {
		c.bots = &bots{t: t, d: d}
		id := c.send(`notify_user {"content":"update"}`)
		waitResultSubmission(t, conn, id, "done")
		if count(t, conn, "SELECT count(*) FROM outbox_messages WHERE source_submission_id=? AND channel='web'", id) != 1 {
			t.Errorf("%s Web notice missing", c.bot)
			continue
		}
		if got := f.next(t); got.Text != "update" {
			t.Fatal(got)
		}
	}
}

func switchChannel(t *testing.T, d *dex, path, platform string, target int64, want int) {
	t.Helper()
	var setup api.Channels
	d.must(t, "GET", path+"?platform="+platform, nil, &setup)
	var channels []api.ChannelBinding
	d.must(t, "GET", "/api/channels", nil, &channels)
	for _, c := range channels {
		if c.Id == setup.ChannelIDs[platform] {
			d.must(t, "PUT", "/api/channels", map[string]any{"channelId": c.Id, "expectedVersion": c.Version, "targetSessionId": target}, nil, want)
			return
		}
	}
	t.Fatalf("no %s channel in %s", platform, path)
}

func TestUserTransfersAllChannelsAndKeepsWebhookAddresses(t *testing.T) {
	t.Parallel()
	// Given a Bot with three paired accounts, including two webhook transports.
	tg, fs, wx := newFakeTelegram(t), newFakeFeishu(t), newFakeWechat(t)
	cfg := app.Config{DataDir: t.TempDir(), TelegramAPIURL: tg.srv.URL, FeishuAPIURL: fs.server.URL, WechatAPIURL: wx.srv.URL, WechatCDNURL: wx.srv.URL + "/c2c", WechatHTTPClient: wx.srv.Client(), Version: "test"}
	d := startDexWith(t, cfg)
	d.setModel(t, "echo")
	host := d.createCoder(t)
	path := "/api/bots/" + host.ID + "/channels"
	telegramPath := "/hooks/channels/telegram/" + host.ID
	feishuPath := "/hooks/channels/feishu/" + host.ID
	const secret = "fixture-secret"
	d.must(t, "PUT", path+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}, "transport": "webhook", "webhook": map[string]string{"url": "https://hooks.example.test" + telegramPath, "secretToken": secret}}, nil)
	tg.nextEvent(t, "setWebhook")
	var setup struct {
		PairingCode string `json:"pairingCode"`
	}
	d.must(t, "PUT", path+"/feishu", map[string]any{"appId": "app", "appSecret": "fixture", "brand": "feishu", "transport": "webhook", "webhook": map[string]string{"verificationToken": "verify-me"}}, &setup)
	postChannelHook(t, d, feishuPath, feishuHookText(t, "pair", "owner", "p2p", "verify-me", "/pair "+setup.PairingCode), nil, 200)
	fs.waitReply(t, "Paired.")
	var login wechatLogin
	d.must(t, "POST", path+"/wechat/login", nil, &login)
	d.must(t, "POST", path+"/wechat/login/"+login.ID+"/poll", map[string]string{}, &login)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		switchChannel(t, d, path, platform, p.MainSessionID, 204)
	}
	var original api.Channels
	d.must(t, "GET", path, nil, &original)
	// When the original Bot is deleted and the app restarts, the old paths still accept verified updates.
	deleteCoder(t, d)
	d.stop()
	d = startDexWith(t, cfg)
	tg.nextEvent(t, "setWebhook")
	// Reusing the original Bot ID must not take over any old webhook or settings.
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES(?,'Replacement','faux','echo',1)`, host.ID); err != nil {
		t.Fatal(err)
	}
	var replacement api.Channels
	d.must(t, "GET", path, nil, &replacement)
	if n := count(t, conn, "SELECT count(*) FROM channels WHERE target_session_id=? AND address=?", replacement.BotMainSessionID, host.ID); n != 0 {
		t.Fatal("address reclaimed")
	}
	postChannelHook(t, d, telegramPath, telegramHookMessage(t, 1, 42, "alpha"), map[string]string{"X-Telegram-Bot-Api-Secret-Token": secret}, 200)
	waitTaskChannelText(t, tg, "echo: alpha")
	postChannelHook(t, d, feishuPath, feishuHookText(t, "beta", "owner", "p2p", "verify-me", "beta"), nil, 200)
	fs.waitReply(t, "echo: beta")
	wx.batch("gamma", wxText(1, "owner", "gamma"))
	if got := wxSentText(wx.next(t)); got != "echo: gamma" {
		t.Fatal(got)
	}
	// Then all three inputs reached the same Project Main, without a new pairing.
	if n := count(t, sessionDB(t, d), "SELECT count(*) FROM submissions WHERE session_id=? AND source='user'", p.MainSessionID); n != 3 {
		t.Fatal(n)
	}
	// The owner can still edit the original accounts without granting them to the replacement.
	account := func(platform string) string { return "/api/channels/" + original.ChannelIDs[platform] }
	var view api.Channels
	d.must(t, "GET", account("telegram"), nil, &view)
	if view.ChannelIDs["telegram"] != original.ChannelIDs["telegram"] || !view.Telegram.Enabled {
		t.Fatal("lost original channel")
	}
	d.must(t, "PUT", account("telegram")+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{}}, nil)
	var pair struct {
		URL string `json:"url"`
	}
	d.must(t, "POST", account("telegram")+"/telegram/pairing", nil, &pair)
	link, err := url.Parse(pair.URL)
	if err != nil {
		t.Fatal(err)
	}
	postChannelHook(t, d, telegramPath, telegramHookMessage(t, 2, 42, "/start "+link.Query().Get("start")), map[string]string{"X-Telegram-Bot-Api-Secret-Token": secret}, 200)
	if got := tg.next(t); got.ChatID != 42 || !strings.Contains(got.Text, "paired") {
		t.Fatal(got)
	}
	d.must(t, "PUT", account("feishu")+"/feishu", map[string]any{"appId": "app", "appSecret": "changed", "brand": "feishu"}, &setup)
	d.must(t, "POST", account("wechat")+"/wechat/login", nil, &login)
	d.must(t, "POST", account("wechat")+"/wechat/login/"+login.ID+"/poll", map[string]string{}, &login)
	if login.Active || login.Status != "confirmed" {
		t.Fatal(login.Status)
	}
	d.must(t, "POST", account("telegram")+"/wechat/login", nil, nil, 404)
	d.must(t, "GET", path+"?platform=telegram", nil, &replacement)
	if replacement.Telegram.Enabled || replacement.ChannelIDs["telegram"] == original.ChannelIDs["telegram"] {
		t.Fatal("replacement reclaimed the original account")
	}
}

func TestUserDistinguishesTwoAccountsForTheSamePeer(t *testing.T) {
	t.Parallel()
	// Given two Telegram accounts with the same private recipient.
	a, b := newFakeTelegram(t), newFakeTelegram(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for id, f := range map[string]*fakeTelegram{"111": a, "222": b} {
			if method, ok := strings.CutPrefix(r.URL.Path, "/bot"+id+":fixture/"); ok {
				if method == "getMe" {
					fmt.Fprintf(w, `{"ok":true,"result":{"id":%s,"username":"test_bot"}}`, id)
					return
				}
				r.URL.Path = "/bot" + fakeToken + "/" + method
				f.serve(w, r)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: srv.URL})
	d.setModel(t, "tool")
	from := d.createCoder(t)
	path := "/api/bots/" + from.ID + "/channels"
	for p, id := range map[string]string{path: "111", "/api/bots/default/channels": "222"} {
		d.must(t, "PUT", p+"/telegram", map[string]any{"token": id + ":fixture", "allowedUsers": []int64{42}}, nil)
	}
	// When both accounts point at the receiving Bot, reads identify both and writes require an exact account.
	switchChannel(t, d, path, "telegram", d.mainSession(t), 204)
	session := d.newSession(t).ID
	for tool, expected := range map[string]string{"channel_status": `"running"`, "channel_pairing": "true"} {
		got := taskTool(t, d, session, tool, map[string]string{})
		if !strings.Contains(got, `"111":`+expected) || !strings.Contains(got, `"222":`+expected) || strings.Contains(got, "fixture") {
			t.Errorf("%s: %s", tool, got)
		}
	}
	change := func(op, target string) string {
		return taskTool(t, d, session, "channel_request_change", map[string]string{"operation": op, "target": target})
	}
	if got := change("disconnect", "telegram"); !strings.HasPrefix(got, "tool error:") {
		t.Fatal(got)
	}
	const target = "111/telegram:42"
	link := channelApprovalPath(t, change("set_notification_target", target))
	page := reviewChannelChange(t, d, d.srv.Client(), "GET", link, "", 200)
	if !strings.Contains(page, "111") || !strings.Contains(page, "telegram:42") {
		t.Error("approval omitted account or peer")
	}
	// Then the receiving Bot can send an Automation through the transferred account.
	body := map[string]any{"name": "Check", "prompt": `automation_report {"outcome":"changed","summary":"For B"}`, "schedule": map[string]string{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]string{"mode": "target", "targetId": target}}
	var routine automationInfo
	d.must(t, "POST", "/api/bots/default/automations", body, &routine, 201)
	run := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, run.ID)
	if got := a.next(t); got.ChatID != 42 || !strings.Contains(got.Text, "Check: changed") || len(b.sent) != 0 {
		t.Fatal(got)
	}
}

func TestUserMovesChannelAcrossBotsWithVersionConflict(t *testing.T) {
	t.Parallel()
	// Given a configured channel and an Automation on A.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.setModel(t, "tool")
	b := d.createCoder(t)
	var settings api.Channels
	d.must(t, "GET", "/api/bots/default/channels", nil, &settings)
	id := settings.ChannelIDs["telegram"]
	body := map[string]any{"name": "Check", "prompt": `automation_report {"outcome":"changed","summary":"A private"}`, "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]string{"mode": "target", "targetId": "123/telegram:42"}}
	var routine struct {
		ID string `json:"id"`
	}
	d.must(t, "POST", "/api/bots/default/automations", body, &routine, 201)
	// When one editor picks B without a Main, a stale editor cannot overwrite the change.
	d.must(t, "PUT", "/api/channels", map[string]any{"channelId": id, "expectedVersion": 0, "botId": b.ID}, nil, 204)
	d.must(t, "PUT", "/api/channels", map[string]any{"channelId": id, "expectedVersion": 0, "botId": "default"}, nil, 409)
	run := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, run.ID)
	f.message(1, 42, 42, "B only")
	if got := f.next(t); got.Text != "echo: B only" {
		t.Fatal(got)
	}
	// Then B owns the input, and no notification for A was sent to B.
	conn := sessionDB(t, d)
	if count(t, conn, "SELECT count(*) FROM submissions s JOIN sessions c ON c.id=s.session_id WHERE c.bot_id=? AND c.channel_key='main' AND s.origin='telegram:42'", b.ID) != 1 || count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='automation'") != 0 {
		t.Fatal("wrong Bot scope")
	}
	d.must(t, "PUT", "/api/channels", map[string]any{"channelId": id, "expectedVersion": 1, "botId": "default"}, nil, 204)
	d.must(t, "PUT", "/api/channels", map[string]any{"channelId": id, "expectedVersion": 0, "botId": b.ID}, nil, 409)
}

func TestUserDeletesTheCurrentChannelDestination(t *testing.T) {
	t.Parallel()
	// Given a paired Channel moved to another Bot.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	b := d.createCoder(t)
	const path = "/api/bots/default/channels"
	var before, after api.Channels
	d.must(t, "GET", path, nil, &before)
	id := before.ChannelIDs["telegram"]
	d.must(t, "PUT", "/api/channels", map[string]any{"channelId": id, "expectedVersion": 0, "botId": b.ID}, nil, 204)
	f.message(1, 42, 42, "previous")
	waitTaskChannelText(t, f, "echo: previous")
	waitQuiet(t, sessionDB(t, d))
	// When the owner deletes its current destination, the old editor cannot change a new account.
	deleteCoder(t, d)
	d.must(t, "GET", path, nil, &after)
	if after.ChannelIDs["telegram"] != "" || count(t, sessionDB(t, d), "SELECT count(*) FROM telegram_settings") != 0 {
		t.Fatal("deleted Channel or pairing survived")
	}
	d.must(t, "PUT", "/api/channels", map[string]any{"channelId": id, "expectedVersion": 1, "botId": "default"}, nil, 400)
	// Then a new account can use the original setup page.
	d.must(t, "PUT", path+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	d.setModel(t, "echo")
	f.message(1, 42, 42, "previous")
	f.message(2, 42, 42, "fresh")
	if got := f.next(t); got.Text != "echo: fresh" {
		t.Fatal(got)
	}
}
