package app_test

import (
	"fmt"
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
				switchChannel(t, d, "/api/bots/default/channels", platform, p.MainSessionID, 204)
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
			switchChannel(t, d, "/api/bots/default/channels", platform, sid, 400)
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
					switchChannel(t, d, path, platform, p.MainSessionID, 204)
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
	switchChannel(t, d, "/api/bots/default/channels", platform, p.MainSessionID, 204)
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
	switchChannel(t, d, "/api/bots/default/channels", platform, b.MainSessionID, 204)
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
