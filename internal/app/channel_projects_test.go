package app_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/dbtest"
)

func TestUserRoutesChannelToProjectMain(t *testing.T) {
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			// Given an existing pairing and two projects with the same Coordinator.
			e := newMainEntry(t, platform)
			var a, b bot.Project
			e.d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &a, 201)
			e.d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &b, 201)
			// When the owner switches A to B to A and then back to Bot Main.
			for i, p := range []bot.Project{a, b, a, {MainSessionID: e.d.mainSession(t)}} {
				e.d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": p.MainSessionID}, nil, 204)
				text := []string{"first", "second", "third", "fourth"}[i]
				e.send(text)
				// Then each reply reaches the paired peer from the selected Main.
				e.wait(t, "echo: "+text)
				var id int64
				if err := sessionDB(t, e.d).QueryRowContext(t.Context(), "SELECT session_id FROM submissions WHERE origin=? ORDER BY rowid DESC LIMIT 1", e.peer).Scan(&id); err != nil || id != p.MainSessionID {
					t.Fatalf("got %d want %d: %v", id, p.MainSessionID, err)
				}
			}
		})
	}
}

func TestUserPairsFreshSlotsBeforeProjectInput(t *testing.T) {
	// Given an installation with no Dex or Cherry channel credentials.
	tg, fs, wx := newFakeTelegram(t), newFakeFeishu(t), newFakeWechat(t)
	cfg := app.Config{DataDir: t.TempDir(), TelegramAPIURL: tg.srv.URL, FeishuAPIURL: fs.server.URL, WechatAPIURL: wx.srv.URL, WechatCDNURL: wx.srv.URL + "/c2c", WechatHTTPClient: wx.srv.Client(), Version: "test"}
	d := startDexWith(t, cfg)
	var host apiBot
	d.must(t, "GET", "/api/bots/default", nil, &host)
	host.Name = "Host"
	d.must(t, "PUT", "/api/bots/default", host, nil)
	for _, name := range []string{"Dex", "Cherry"} {
		var old apiBot
		d.must(t, "POST", "/api/bots", map[string]string{"name": name}, &old, 201)
		if err := dbtest.DeleteBot(t.Context(), sessionDB(t, d), old.ID); err != nil {
			t.Fatal(err)
		}
	}
	d.setModel(t, "echo")
	var a, b bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Dex"}, &a, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Cherry"}, &b, 201)
	// When the owner selects each Main before entering credentials or scanning.
	for platform, id := range map[string]int64{"telegram": a.MainSessionID, "feishu": b.MainSessionID, "wechat": a.MainSessionID} {
		d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": id}, nil, 204)
	}
	d.must(t, "PUT", "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{}}, nil)
	var pair struct {
		URL string `json:"url"`
	}
	d.must(t, "POST", "/api/bots/default/channels/telegram/pairing", nil, &pair)
	link, err := url.Parse(pair.URL)
	if err != nil {
		t.Fatal(err)
	}
	tg.message(1, 42, 42, "/start "+link.Query().Get("start"))
	if got := tg.next(t); !strings.Contains(got.Text, "paired") {
		t.Fatal(got)
	}
	pairFeishu(t, d, fs)
	connectWechat(t, d)
	d.stop()
	d = startDexWith(t, cfg)
	// Then the first inputs after restart reach the two selected Mains only.
	tg.message(2, 42, 42, "alpha")
	if got := tg.next(t); got.Text != "echo: alpha" {
		t.Fatal(got)
	}
	fs.text(t, "beta", "owner", "p2p", "beta")
	fs.waitReply(t, "echo: beta")
	wx.batch("gamma", wxText(1, "owner", "gamma"))
	if got := wxSentText(wx.next(t)); got != "echo: gamma" {
		t.Fatal(got)
	}
	conn := sessionDB(t, d)
	for peer, id := range map[string]int64{"telegram:42": a.MainSessionID, "wechat:owner": a.MainSessionID, "feishu:owner": b.MainSessionID} {
		if n := count(t, conn, "SELECT count(*) FROM submissions WHERE origin=? AND session_id=?", peer, id); n != 1 {
			t.Fatalf("%s: %d", peer, n)
		}
	}
}

func TestUserProjectChannelNoticesAndQuestions(t *testing.T) {
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			// Given a project with an existing private channel.
			e := newMainEntry(t, platform)
			e.d.setModel(t, "tool")
			var p bot.Project
			e.d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)
			e.d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": p.MainSessionID}, nil, 204)
			e.d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": 9999999}, nil, 400)
			e.d.must(t, "PUT", "/api/bots/default/channels", map[string]string{"platform": platform}, nil, 400)
			// When work sends an implicit notice and then asks the owner to choose.
			e.send(`notify_user {"content":"Atlas ready"}`)
			e.wait(t, "Atlas ready")
			e.send(askJSON)
			// Then the question links to the Project Main and switching dismisses it.
			eventually(t, "project question", func() (bool, any) {
				for _, sent := range e.sends() {
					if strings.Contains(sent.Text, "banner flicker") && strings.Contains(sent.Text, "/b/coordinator/s/") {
						return true, sent
					}
				}
				return false, e.sends()
			})
			e.d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": platform, "targetSessionId": e.d.mainSession(t)}, nil, 204)
			if n := count(t, sessionDB(t, e.d), "SELECT count(*) FROM questions WHERE session_id=? AND status='dismissed'", p.MainSessionID); n != 1 {
				t.Fatal(n)
			}
		})
	}
}

func TestUserSwitchesProjectWithTelegramButtons(t *testing.T) {
	// Given an open question on Atlas.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.setModel(t, "tool")
	var a, b bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &a, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &b, 201)
	bind := func(p bot.Project) {
		d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": "telegram", "targetSessionId": p.MainSessionID}, nil, 204)
	}
	bind(a)
	f.message(1, 42, 7, askJSON)
	asked := f.next(t)
	old := f.button(t, asked.ID, "Investigate only")
	// When the channel returns from Boreal and gets a new question.
	bind(b)
	f.reply(2, 42, 7, "stale decision", asked.ID)
	f.message(3, 42, 7, `notify_user {"content":"hello Boreal"}`)
	if got := f.next(t); got.Text != "hello Boreal" {
		t.Fatal(got)
	}
	if n := count(t, sessionDB(t, d), "SELECT count(*) FROM submissions WHERE session_id=? AND origin='telegram:7' AND source='user'", b.MainSessionID); n != 1 {
		t.Fatalf("Boreal received %d inputs, want only the greeting", n)
	}
	bind(a)
	f.message(4, 42, 7, askJSON)
	current := f.next(t)
	button := f.button(t, current.ID, "Investigate only")
	// Then only the current button can admit an answer.
	f.callback(5, 42, 7, 0, asked.ID, old)
	if result := f.callbackResult(t); result.Text == "Accepted." {
		t.Fatal("old button accepted")
	}
	f.callback(6, 42, 7, 0, current.ID, button)
	if result := f.callbackResult(t); result.Text != "Accepted." {
		t.Fatal(result)
	}
	eventually(t, "one answer to current question", func() (bool, any) {
		n := count(t, sessionDB(t, d), "SELECT count(*) FROM questions WHERE session_id=? AND status='answered'", a.MainSessionID)
		return n == 1, n
	})
}

func TestUserProjectNotificationScope(t *testing.T) {
	// Given two Projects with the same Coordinator and a paired Telegram account with two recipients.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42, 43)
	d.setModel(t, "tool")
	var a, b bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &a, 201)
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Boreal"}, &b, 201)
	d.must(t, "PUT", "/api/bots/default/channels", map[string]any{"platform": "telegram", "targetSessionId": a.MainSessionID}, nil, 204)
	d.must(t, "PUT", "/api/bots/default/notification-targets", map[string]string{"targetId": "123/telegram:42"}, nil)
	conn := sessionDB(t, d)
	notify := func(p bot.Project, body, channel string) {
		c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
		id := c.send("notify_user " + taskJSON(t, map[string]string{"content": body, "channel": channel}))
		waitResultSubmission(t, conn, id, "done")
	}
	// When Atlas has no source, the only primary is eligible. A more recent incoming chat takes precedence.
	notify(a, "primary", "")
	if got := f.next(t); got.ChatID != 42 || got.Text != "primary" {
		t.Fatal(got)
	}
	f.message(1, 43, 43, `notify_user {"content":"new peer"}`)
	if got := f.next(t); got.ChatID != 43 || got.Text != "new peer" {
		t.Fatal(got)
	}
	notify(a, "latest", "")
	if got := f.next(t); got.ChatID != 43 || got.Text != "latest" {
		t.Fatal(got)
	}
	// Then explicit peers stay in scope and a platform with multiple recipients is ambiguous.
	notify(b, "cross-project", "telegram:42")
	notify(a, "ambiguous", "telegram")
	notify(a, "explicit", "telegram:42")
	if got := f.next(t); got.ChatID != 42 || got.Text != "explicit" {
		t.Fatal(got)
	}
	if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE channel='telegram' AND body IN ('cross-project','ambiguous')"); n != 0 {
		t.Fatal(n)
	}
}

func TestUserBindsOnlyAuthorizedMainSessionIDs(t *testing.T) {
	t.Parallel()
	// Given a new Bot without a Main and an unrelated Bot.
	d := startDex(t, t.TempDir(), "")
	var host apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Host"}, &host, 201)
	path := "/api/bots/" + host.ID + "/channels"
	var settings struct {
		Main    int64            `json:"botMainSessionId"`
		Targets map[string]int64 `json:"targetSessionIds"`
	}
	// When the owner opens channel settings, all slots use the new Main.
	d.must(t, "GET", path, nil, &settings)
	var main, chat sessionInfo
	d.must(t, "GET", "/api/bots/"+host.ID+"/sessions/main", nil, &main)
	d.must(t, "POST", "/api/bots/"+host.ID+"/sessions", nil, &chat, 201)
	if settings.Main != main.ID || len(settings.Targets) != 3 {
		t.Fatalf("settings %+v, Main %d", settings, main.ID)
	}
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		if settings.Targets[platform] != main.ID {
			t.Fatal(settings)
		}
		// Then neither a different Bot nor an ordinary chat can receive this slot.
		for _, id := range []int64{0, -1, d.mainSession(t), chat.ID, 999999} {
			d.must(t, "PUT", path, map[string]any{"platform": platform, "targetSessionId": id}, nil, 400)
		}
		d.must(t, "PUT", path, map[string]any{"platform": platform, "targetSessionId": main.ID}, nil, 204)
	}
}
