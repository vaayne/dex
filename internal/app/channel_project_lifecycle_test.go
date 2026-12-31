package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/task"
)

func TestUserProjectTaskChannelWake(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			e := newMainEntry(t, platform)
			d := e.d
			conn := sessionDB(t, d)
			registerCLIProvider(t, d)
			var a, b bot.Project
			dir := filepath.Join(e.dir, "agents", "default", "workspace")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			main := d.mainSession(t)
			d.setModel(t, "tool")
			d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &a, 201)
			d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &b, 201)
			bind := func(p bot.Project) {
				d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": p.MainSessionID}, nil, 204)
			}
			d.setModel(t, "echo")
			e.send("ready")
			e.wait(t, "echo: ready")
			initial := len(e.sends())
			waitQuiet(t, conn)
			// A Project Task still asks the assignee Bot Main for decisions.
			var work api.TaskSummary
			d.must(t, "POST", "/api/tasks", map[string]string{"projectId": a.ID, "title": "Check Atlas", "assigneeBotId": "default", "status": "in_progress"}, &work, 201)
			waitQuiet(t, conn)
			d.setModel(t, "tool")
			d.must(t, "PATCH", fmt.Sprintf("/api/bots/default/sessions/%d/settings", main), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
			release := holdCLIMCP(t, dir)
			sid := *work.ResponsibleSessionId
			d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": sid}, nil, 400)
			d.send(t, sid, askJSON)
			q := d.awaitQuestion(t, sid, "open")
			wake := task.AttentionWakePrefix(work.Id, 1) + "question:" + q.ID
			client := connectCLIMCP(t, awaitCLIMCP(t, dir))
			if n := count(t, conn, "SELECT count(*) FROM submissions WHERE id=? AND source='wake' AND session_id=?", wake, main); n != 1 {
				t.Fatalf("assignee wake count %d", n)
			}
			if len(e.sends()) != initial {
				t.Fatalf("question leaked: %v", e.sends())
			}
			// The notification must come from the wake itself, without a new user turn.
			requireCLIToolText(t, client, "notify_user", map[string]any{"content": "Atlas needs input", "final": false})
			e.wait(t, "Atlas needs input")
			if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE source_submission_id=? AND channel=? AND body=?", wake, platform, "Atlas needs input"); n != 1 {
				t.Fatalf("wake notices %d", n)
			}
			// The same turn loses the channel when the owner selects a Project.
			bind(a)
			requireCLIToolText(t, client, "notify_user", map[string]any{"content": "Bot private"})
			finishCLIMCP(t, release, d, wake)
			if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE source_submission_id=? AND channel='web' AND body='Bot private' AND session_id=?", wake, main); n != 1 {
				t.Fatalf("private notices %d", n)
			}
			e.send(`notify_user {"content":"Atlas ready"}`)
			e.wait(t, "Atlas ready")
			bind(b)
			c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: a.MainSessionID}
			id := c.send(`notify_user {"content":"Atlas only"}`)
			waitResultSubmission(t, conn, id, "done")
			if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE source_submission_id=? AND channel='web' AND body='Atlas only' AND session_id=?", id, a.MainSessionID); n != 1 {
				t.Fatalf("Atlas private notices %d", n)
			}
			if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE channel=? AND body IN ('Bot private','Atlas only')", platform); n != 0 {
				t.Fatalf("stale channel notices %d", n)
			}
			e.send(`notify_user {"content":"Boreal ready"}`)
			e.wait(t, "Boreal ready")
			if len(e.sends()) != initial+3 {
				t.Fatal(e.sends())
			}
		})
	}
}

func TestUserProjectChannelRePair(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"fresh", "replay", "restart", "other-account"} {
		t.Run(mode, func(t *testing.T) {
			testProjectChannelRePair(t, mode)
		})
	}
}

func testProjectChannelRePair(t *testing.T, mode string) {
	f, other := newFakeTelegram(t), newFakeTelegram(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/bot456:other/") {
			if strings.HasSuffix(r.URL.Path, "/getMe") {
				fmt.Fprint(w, `{"ok":true,"result":{"id":456,"username":"other_bot"}}`)
				return
			}
			r.URL.Path = strings.Replace(r.URL.Path, "456:other", fakeToken, 1)
			other.serve(w, r)
			return
		}
		f.serve(w, r)
	}))
	t.Cleanup(srv.Close)
	fs, wx := newFakeFeishu(t), newFakeWechat(t)
	cfg := app.Config{DataDir: t.TempDir(), TelegramAPIURL: srv.URL, FeishuAPIURL: fs.server.URL, WechatAPIURL: wx.srv.URL, WechatCDNURL: wx.srv.URL + "/c2c", WechatHTTPClient: wx.srv.Client(), Version: "test"}
	d := startDexWith(t, cfg)
	d.setModel(t, "tool")
	old := d.createCoder(t)

	var host apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Host"}, &host, 201)
	d.must(t, "PUT", "/api/bots/default/channels/telegram", map[string]any{"token": "456:other", "allowedUsers": []int64{99}}, nil)
	pair := func(id string, seq int64) {
		t.Helper()
		path := "/api/bots/" + id + "/channels/telegram"
		d.must(t, "PUT", path, map[string]any{"token": fakeToken, "allowedUsers": []int64{}}, nil)
		var p struct {
			URL string `json:"url"`
		}
		d.must(t, "POST", path+"/pairing", nil, &p)
		u, err := url.Parse(p.URL)
		if err != nil {
			t.Fatal(err)
		}
		f.message(seq, 42, 42, "/start "+u.Query().Get("start"))
		if got := f.next(t); !strings.Contains(got.Text, "paired") {
			t.Fatal(got)
		}
	}
	connect := func(id, label, appID string, seq uint64) {
		t.Helper()
		base := "/api/bots/" + id + "/channels/"
		var resp struct {
			PairingCode string `json:"pairingCode"`
		}
		d.must(t, "PUT", base+"feishu", map[string]string{"appId": appID, "appSecret": "app-secret", "brand": "feishu"}, &resp)
		if resp.PairingCode == "" {
			t.Fatal("missing Feishu pairing code")
		}
		fs.text(t, label+"pair", "owner", "p2p", "/pair "+resp.PairingCode)
		input := label + "input"
		if label == "new" {
			switch mode {
			case "other-account":
				input = "oldinput"
			case "replay", "restart":
				fs.text(t, "oldinput", "owner", "p2p", "old Feishu")
			}
		}
		fs.text(t, input, "owner", "p2p", label+" Feishu")
		fs.waitReply(t, "echo: "+label+" Feishu")
		var login wechatLogin
		d.must(t, "POST", base+"wechat/login", nil, &login)
		d.must(t, "POST", base+"wechat/login/"+login.ID+"/poll", map[string]string{}, &login)
		if login.Status != "confirmed" {
			t.Fatal(login.Status)
		}
		if label == "new" && (mode == "replay" || mode == "restart") {
			// The old batch must advance the cursor without restoring its reply credential.
			db := sessionDB(t, d)
			eventually(t, "discarded old WeChat batch", func() (bool, any) {
				n := count(t, db, "SELECT count(*) FROM wechat_runtime WHERE cursor='old' AND context_token=''")
				return n == 1, n
			})
		}
		wx.batch(label, wxText(seq, "owner", label+" WeChat"))
		if got := wxSentText(wx.next(t)); got != "echo: "+label+" WeChat" {
			var session int64
			if err := sessionDB(t, d).QueryRowContext(t.Context(), "SELECT s.session_id FROM submissions s JOIN projects p ON p.main_session_id=s.session_id WHERE s.origin='wechat:owner' AND content='old WeChat' ORDER BY s.rowid DESC LIMIT 1").Scan(&session); err != nil {
				t.Fatal(err)
			}
			t.Fatalf("got %q after %s login, old input executed in Project Main %d", got, label, session)
		}
	}
	connect(old.ID, "old", "app", 1)
	old.ModelID = "tool"
	d.must(t, "PUT", "/api/bots/"+old.ID, old, nil)
	pair(old.ID, 1)
	f.message(2, 42, 42, askJSON)
	asked := f.next(t)
	button := f.button(t, asked.ID, "Investigate only")
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	var oldMain int64
	if err := conn.QueryRowContext(t.Context(), "SELECT session_id FROM questions WHERE status='open'").Scan(&oldMain); err != nil {
		t.Fatal(err)
	}
	deleteCoder(t, d)
	if count(t, conn, "SELECT count(*) FROM wechat_runtime") != 0 || count(t, conn, "SELECT count(*) FROM channel_receipts WHERE bot_id=?", old.ID) != 0 {
		t.Fatal("deleted Bot still owns runtime or receipt data")
	}
	appID, next := "app", uint64(2)
	switch mode {
	case "restart":
		d.stop()
		d = startDexWith(t, cfg)
	case "fresh", "other-account":
		// A fresh server feed leaves the old account's history intact.
		account := "bot1"
		if mode == "other-account" {
			appID, account, next = "second-app", "bot2", 1
		}
		feed := newFakeWechat(t)
		wx.mu.Lock()
		wx.statuses = []map[string]any{{"status": "confirmed", "bot_token": "second-secret", "ilink_bot_id": account, "ilink_user_id": "owner", "baseurl": feed.srv.URL}}
		wx.mu.Unlock()
		wx = feed
	}
	d.setModel(t, "tool")
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Coder"}, &p, 201)
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		d.must(t, "PUT", "/api/bots/"+host.ID+"/channels", map[string]any{"platform": platform, "targetSessionId": p.MainSessionID}, nil, 204)
	}
	setBotSessionModel(t, d, "coordinator", p.MainSessionID, "echo")
	connect(host.ID, "new", appID, next)
	waitQuiet(t, conn)
	if n := count(t, conn, "SELECT count(*) FROM submissions WHERE session_id=? AND origin IN ('feishu:owner','wechat:owner')", p.MainSessionID); n != 2 {
		t.Fatalf("project inputs %d", n)
	}
	setBotSessionModel(t, d, "coordinator", p.MainSessionID, "tool")
	if mode == "restart" {
		// Authorize the sender before polling replays the old Telegram question.
		d.must(t, "PUT", "/api/bots/"+host.ID+"/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	} else {
		pair(host.ID, 3)
	}
	d.must(t, "GET", fmt.Sprintf("/api/bots/%s/sessions/%d", old.ID, oldMain), nil, nil, 404)
	f.message(4, 42, 42, askJSON)
	current := f.next(t)
	fresh := f.button(t, current.ID, "Investigate only")
	if n := count(t, conn, "SELECT count(*) FROM questions WHERE session_id=? AND status='open'", p.MainSessionID); n != 1 {
		t.Fatalf("project questions %d", n)
	}
	f.callback(5, 42, 42, 0, asked.ID, button)
	if got := f.callbackResult(t); got.Text == "Accepted." {
		t.Fatal("old approval accepted")
	}
	f.callback(6, 42, 42, 0, current.ID, fresh)
	if got := f.callbackResult(t); got.Text != "Accepted." {
		t.Fatal(got)
	}
	other.message(2, 99, 99, `notify_user {"content":"still paired"}`)
	if got := other.next(t); got.ChatID != 99 || got.Text != "still paired" {
		t.Fatal(got)
	}
}

func TestUserSwitchInvalidatesUnusedPairingCodes(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "feishu"} {
		for _, mode := range []string{"switch", "return"} {
			t.Run(platform+"/"+mode, func(t *testing.T) {
				tg, fs := newFakeTelegram(t), newFakeFeishu(t)
				d := startDexWith(t, app.Config{DataDir: t.TempDir(), TelegramAPIURL: tg.srv.URL, FeishuAPIURL: fs.server.URL})
				var a, b bot.Project
				d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &a, 201)
				d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &b, 201)
				const path = "/api/bots/default/channels"
				bind := func(p bot.Project) {
					d.must(t, "PUT", path, map[string]any{"platform": platform, "targetSessionId": p.MainSessionID}, nil, 204)
				}
				bind(a)
				if platform == "telegram" {
					d.must(t, "PUT", path+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{}}, nil)
				}
				issue := func() string {
					t.Helper()
					var pair struct {
						URL  string `json:"url"`
						Code string `json:"pairingCode"`
					}
					if platform == "telegram" {
						d.must(t, "POST", path+"/telegram/pairing", nil, &pair)
						u, err := url.Parse(pair.URL)
						if err != nil {
							t.Fatal(err)
						}
						return u.Query().Get("start")
					}
					d.must(t, "PUT", path+"/feishu", map[string]string{"appId": "app", "appSecret": "app-secret", "brand": "feishu"}, &pair)
					return pair.Code
				}
				old := issue()
				if old == "" {
					t.Fatal("no initial code")
				}
				bind(b)
				if mode == "return" {
					bind(a)
				}
				conn := sessionDB(t, d)
				if platform == "telegram" {
					tg.message(1, 99, 99, "/start "+old)
					eventually(t, "old code processed", func() (bool, any) { offset := tg.pollOffset.Load(); return offset >= 2, offset })
					if count(t, conn, "SELECT count(*) FROM telegram_settings WHERE allowed_users<>''") != 0 {
						t.Fatal("old Telegram code paired a new user")
					}
					tg.message(2, 42, 42, "/start "+issue())
					if got := tg.next(t); got.ChatID != 42 || !strings.Contains(got.Text, "paired") {
						t.Fatal(got)
					}
				} else {
					fs.text(t, "old", "stranger", "p2p", "/pair "+old)
					if count(t, conn, "SELECT count(*) FROM feishu_settings WHERE owner_id<>''") != 0 {
						t.Fatal("old Feishu code paired a new user")
					}
					fs.text(t, "new", "owner", "p2p", "/pair "+issue())
					fs.waitReply(t, "Paired.")
				}
			})
		}
	}
}

func TestUserReadsProjectAndTaskNoticesAfterChannelDelivery(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			testProjectAndTaskNotices(t, platform)
		})
	}
}

func testProjectAndTaskNotices(t *testing.T, platform string) {
	e := newMainEntry(t, platform)
	d := e.d
	d.setModel(t, "tool")
	coder := d.createCoder(t)
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
	d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": p.MainSessionID}, nil, 204)
	e.send(`notify_user {"content":"ready"}`)
	e.wait(t, "ready")
	var work api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"projectId": p.ID, "title": "Check Atlas", "assigneeBotId": coder.ID, "status": "in_progress"}, &work, 201)
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	setBotSessionModel(t, d, coder.ID, *work.ResponsibleSessionId, "tool")
	for name, c := range map[string]botSession{"main": {bot: "coordinator", id: p.MainSessionID}, "task": {bot: coder.ID, id: *work.ResponsibleSessionId}} {
		t.Run(name, func(t *testing.T) {
			c.bots = &bots{t: t, d: d}
			body := "Update from " + c.bot
			id := c.send("notify_user " + taskJSON(t, map[string]string{"content": body}))
			waitResultSubmission(t, conn, id, "done")
			e.wait(t, body)
			if count(t, conn, "SELECT count(*) FROM outbox_messages WHERE channel='web' AND source_submission_id=? AND bot_id=?", id, c.bot) != 1 {
				t.Fatal("Web notice missing from session owner")
			}
			waitTimelineNotice(t, c.watch(), body, true)
		})
	}

	// Once Boreal has a live route, Atlas Task updates still belong only to Atlas.
	var b bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &b, 201)
	d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": b.MainSessionID}, nil, 204)
	e.send(`notify_user {"content":"Boreal ready"}`)
	e.wait(t, "Boreal ready")
	taskSession := botSession{bots: &bots{t: t, d: d}, bot: coder.ID, id: *work.ResponsibleSessionId}
	id := taskSession.send(`notify_user {"content":"Private Atlas update"}`)
	waitResultSubmission(t, conn, id, "done")
	waitTimelineNotice(t, taskSession.watch(), "Private Atlas update", true)
	if count(t, conn, "SELECT count(*) FROM outbox_messages WHERE source_submission_id=? AND channel<>'web'", id) != 0 {
		t.Fatal("Atlas Task used a channel after the switch to Boreal")
	}
}
