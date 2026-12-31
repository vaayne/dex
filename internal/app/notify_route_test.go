package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/app"
)

// wxSends lists the text messages that the fake WeChat service accepted.
func wxSends(t *testing.T, f *fakeWechat) []channelSend {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []channelSend
	for _, r := range f.requests {
		if r.Path != "/ilink/bot/sendmessage" {
			continue
		}
		raw, err := json.Marshal(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		var sent wechatSent
		if err := json.Unmarshal(raw, &sent); err != nil {
			t.Fatal(err)
		}
		out = append(out, channelSend{Peer: "wechat:" + sent.Msg.To, Text: wxSentText(sent)})
	}
	return out
}

func tgSends(f *fakeTelegram) []channelSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deliveries)
}

func waitSend(t *testing.T, what string, sends func() []channelSend, want channelSend) {
	t.Helper()
	eventually(t, what, func() (bool, any) {
		got := sends()
		return slices.Contains(got, want), got
	})
}

type notifyRoute struct{ Peer, Account string }

// waitNotifyRoutes waits for the proactive Outbox rows of body and returns their frozen routes.
func waitNotifyRoutes(t *testing.T, conn *sql.DB, body string) []notifyRoute {
	t.Helper()
	var routes []notifyRoute
	eventually(t, "proactive Outbox row "+body, func() (bool, any) {
		routes = nil
		rows, err := conn.QueryContext(t.Context(), `SELECT peer, coalesce(channel_context ->> 'accountId', '') FROM outbox_messages WHERE kind = 'proactive' AND channel <> 'web' AND body = ?`, body)
		if err != nil {
			return false, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var r notifyRoute
			if err := rows.Scan(&r.Peer, &r.Account); err != nil {
				return false, err
			}
			routes = append(routes, r)
		}
		if err := rows.Err(); err != nil {
			return false, err
		}
		return len(routes) > 0, routes
	})
	return routes
}

func TestUserImplicitNotificationFollowsLatestChannelInput(t *testing.T) {
	t.Parallel()
	// Given one Bot with Telegram owner 42 as the static default target and a paired WeChat owner.
	tg, wx := newFakeTelegram(t), newFakeWechat(t)
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, TelegramAPIURL: tg.srv.URL, WechatAPIURL: wx.srv.URL, WechatCDNURL: wx.srv.URL + "/c2c", WechatHTTPClient: wx.srv.Client(), Version: "test"}
	d := startDexWith(t, cfg)
	d.setModel(t, "echo")
	d.must(t, http.MethodPut, d.channel(t, "default", "telegram")+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	connectWechat(t, d)
	type target struct {
		ID       string `json:"id"`
		Platform string `json:"platform"`
	}
	var targets struct {
		Targets []target `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	i := slices.IndexFunc(targets.Targets, func(x target) bool { return x.Platform == "telegram" })
	if i < 0 {
		t.Fatalf("no Telegram target: %+v", targets)
	}
	d.must(t, http.MethodPut, "/api/bots/default/notification-targets", map[string]string{"targetId": targets.Targets[i].ID}, nil)
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	tgPeer, wxPeer := channelSend{Peer: "telegram:42"}, channelSend{Peer: "wechat:owner"}
	at := func(peer channelSend, text string) channelSend { peer.Text = text; return peer }

	// The owner writes from Telegram first, then switches to WeChat and starts two gated jobs there.
	tg.message(1, 42, 42, "from telegram")
	waitSend(t, "Telegram reply", func() []channelSend { return tgSends(tg) }, at(tgPeer, "echo: from telegram"))
	d.setModel(t, "spawn-notify")
	wx.batch("1", wxText(1, "owner", childJSON(t, map[string]string{"title": "Notify: first result", "message": taskGate(t, dir, "first"), "provider": "faux", "modelId": "bash"})))
	waitTaskFile(t, filepath.Join(dir, "first.pid"))
	d.awaitIdle(t, main)
	wx.batch("2", wxText(2, "owner", childJSON(t, map[string]string{"title": "Notify: second result", "message": taskGate(t, dir, "second"), "provider": "faux", "modelId": "bash"})))
	waitTaskFile(t, filepath.Join(dir, "second.pid"))
	d.awaitIdle(t, main)

	// When the first job reports, Main's implicit notification goes only to the WeChat owner.
	releaseResultGate(t, dir, "first")
	if got := waitNotifyRoutes(t, conn, "first result"); !slices.Equal(got, []notifyRoute{{"wechat:owner", "bot1"}}) {
		t.Fatalf("first notification routes=%+v, want only the latest WeChat ingress", got)
	}
	waitSend(t, "WeChat notification", func() []channelSend { return wxSends(t, wx) }, at(wxPeer, "first result"))
	d.awaitIdle(t, main)

	// When the owner writes from Telegram again, the ordinary reply stays on Telegram.
	d.setModel(t, "echo")
	tg.message(2, 42, 42, "back on telegram")
	waitSend(t, "Telegram reply", func() []channelSend { return tgSends(tg) }, at(tgPeer, "echo: back on telegram"))
	d.awaitIdle(t, main)

	// Then the older WeChat job's report follows the newer Telegram ingress.
	d.setModel(t, "spawn-notify")
	releaseResultGate(t, dir, "second")
	if got := waitNotifyRoutes(t, conn, "second result"); !slices.Equal(got, []notifyRoute{{"telegram:42", "123"}}) {
		t.Fatalf("second notification routes=%+v, want only the latest Telegram ingress", got)
	}
	waitSend(t, "Telegram notification", func() []channelSend { return tgSends(tg) }, at(tgPeer, "second result"))
	d.awaitIdle(t, main)

	// An explicit channel still wins over the latest ingress.
	d.setModel(t, "tool")
	d.send(t, main, `notify_user {"content":"explicit wechat","channel":"wechat"}`)
	if got := waitNotifyRoutes(t, conn, "explicit wechat"); !slices.Equal(got, []notifyRoute{{"wechat:owner", "bot1"}}) {
		t.Fatalf("explicit notification routes=%+v", got)
	}
	waitSend(t, "explicit WeChat notification", func() []channelSend { return wxSends(t, wx) }, at(wxPeer, "explicit wechat"))
	d.awaitIdle(t, main)
	for _, sent := range tgSends(tg) {
		if sent.Text == "first result" || sent.Text == "explicit wechat" {
			t.Fatalf("a WeChat notification reached Telegram: %+v", sent)
		}
	}
	for _, sent := range wxSends(t, wx) {
		if sent.Text == "second result" || sent.Text == "echo: back on telegram" {
			t.Fatalf("a Telegram message reached WeChat: %+v", sent)
		}
	}

	// After a restart, the durable ingress order still selects Telegram. Web input does not switch.
	d.stop()
	d = startDexWith(t, cfg)
	conn = sessionDB(t, d)
	d.send(t, main, `notify_user {"content":"after restart"}`)
	if got := waitNotifyRoutes(t, conn, "after restart"); !slices.Equal(got, []notifyRoute{{"telegram:42", "123"}}) {
		t.Fatalf("restarted notification routes=%+v", got)
	}
	waitSend(t, "Telegram notification after restart", func() []channelSend { return tgSends(tg) }, at(tgPeer, "after restart"))
}

// startTelegramAndWechat starts one Bot with Telegram owner 42 as the static default and a
// paired WeChat owner. Telegram uses telegram, polling or webhook settings.
func startTelegramAndWechat(t *testing.T, tg *fakeTelegram, wx *fakeWechat, dir string, telegram map[string]any) *dex {
	t.Helper()
	d := startDexWith(t, app.Config{DataDir: dir, TelegramAPIURL: tg.srv.URL, WechatAPIURL: wx.srv.URL, WechatCDNURL: wx.srv.URL + "/c2c", WechatHTTPClient: wx.srv.Client(), Version: "test"})
	d.setModel(t, "echo")
	if hook, ok := telegram["webhook"].(map[string]string); ok {
		hook["url"] = "https://hooks.example.test" + d.hook(t, "default", "telegram")
	}
	d.must(t, http.MethodPut, d.channel(t, "default", "telegram")+"/telegram", telegram, nil)
	connectWechat(t, d)
	var targets struct {
		Targets []struct {
			ID       string `json:"id"`
			Platform string `json:"platform"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	for _, target := range targets.Targets {
		if target.Platform == "telegram" {
			d.must(t, http.MethodPut, "/api/bots/default/notification-targets", map[string]string{"targetId": target.ID}, nil)
			return d
		}
	}
	t.Fatalf("no Telegram target: %+v", targets)
	return nil
}

func waitCompletedCommand(t *testing.T, conn *sql.DB, peer string, want int) {
	t.Helper()
	eventually(t, "completed command from "+peer, func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM channel_commands WHERE peer = ? AND completed = 1`, peer).Scan(&n)
		return err == nil && n == want, fmt.Sprintf("n=%d err=%v", n, err)
	})
}

func TestUserChannelCommandSwitchesImplicitNotificationOnce(t *testing.T) {
	t.Parallel()
	tg, wx := newFakeTelegram(t), newFakeWechat(t)
	d := startTelegramAndWechat(t, tg, wx, t.TempDir(), map[string]any{"token": fakeToken, "allowedUsers": []int64{42}})
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	d.setModel(t, "tool")
	notify := func(body string) []notifyRoute {
		t.Helper()
		d.send(t, main, `notify_user {"content":"`+body+`"}`)
		d.awaitIdle(t, main)
		return waitNotifyRoutes(t, conn, body)
	}

	// Given the owner's last channel action is /help on WeChat, Main notifies WeChat.
	wx.batch("1", wxText(1, "owner", "/help"))
	waitCompletedCommand(t, conn, "wechat:owner", 1)
	if got := notify("after wechat help"); !slices.Equal(got, []notifyRoute{{"wechat:owner", "bot1"}}) {
		t.Fatalf("after WeChat /help routes=%+v", got)
	}

	// When the owner sends /help on Telegram, and a stranger's /help is rejected, Telegram wins.
	tg.message(1, 42, 42, "/help")
	waitCompletedCommand(t, conn, "telegram:42", 1)
	tg.message(2, 99, 99, "/help")
	eventually(t, "Telegram poll after the stranger", func() (bool, any) { return tg.pollOffset.Load() > 2, tg.pollOffset.Load() })
	if got := notify("after telegram help"); !slices.Equal(got, []notifyRoute{{"telegram:42", "123"}}) {
		t.Fatalf("after Telegram /help routes=%+v", got)
	}

	// A WeChat replay of the earlier /help is not a new command and does not switch back.
	wx.batch("2", wxText(1, "owner", "/help"))
	eventually(t, "WeChat cursor after the replay", func() (bool, any) {
		wx.mu.Lock()
		defer wx.mu.Unlock()
		for _, r := range wx.requests {
			if r.Path == "/ilink/bot/getupdates" && r.Body["get_updates_buf"] == "2" {
				return true, nil
			}
		}
		return false, len(wx.requests)
	})
	waitCompletedCommand(t, conn, "wechat:owner", 1)
	if got := notify("after wechat replay"); !slices.Equal(got, []notifyRoute{{"telegram:42", "123"}}) {
		t.Fatalf("after WeChat replay routes=%+v", got)
	}

	// After a fresh WeChat /help and a WeChat disconnect, nothing falls back to Telegram.
	wx.batch("3", wxText(3, "owner", "/help"))
	waitCompletedCommand(t, conn, "wechat:owner", 2)
	d.must(t, http.MethodDelete, d.channel(t, "default", "wechat")+"/wechat", nil, nil)
	d.send(t, main, `notify_user {"content":"after disconnect"}`)
	d.awaitIdle(t, main)
	var channelRows, webRows int
	if err := conn.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM outbox_messages WHERE channel <> 'web' AND body = 'after disconnect'), (SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND body = 'after disconnect')`).Scan(&channelRows, &webRows); err != nil {
		t.Fatal(err)
	}
	if channelRows != 0 || webRows != 1 {
		t.Fatalf("after disconnect: channel rows=%d Web notices=%d, want 0 and 1", channelRows, webRows)
	}
}

func TestUserOlderTelegramWebhookDoesNotTakeTheNewerWechatRoute(t *testing.T) {
	t.Parallel()
	// Given Telegram callbacks by webhook, with a document download held at the platform.
	tg, wx := newFakeTelegram(t), newFakeWechat(t)
	fileGate := make(chan struct{})
	tg.fileGate = fileGate
	tg.files["held.txt"] = "held download"
	const secret = "telegram-hook-secret"
	d := startTelegramAndWechat(t, tg, wx, t.TempDir(), map[string]any{"token": fakeToken, "allowedUsers": []int64{42}, "transport": "webhook",
		"webhook": map[string]string{"secretToken": secret}})
	tg.nextEvent(t, "setWebhook")
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	postChannelHook(t, d, d.hook(t, "default", "telegram"), []byte(`{"update_id":200,"message":{"message_id":200,"from":{"id":42},"chat":{"id":42,"type":"private"},"document":{"file_id":"held.txt","file_name":"held.txt"}}}`),
		map[string]string{"X-Telegram-Bot-Api-Secret-Token": secret}, http.StatusOK)
	tg.nextEvent(t, "download")
	var hookAt int64
	if err := conn.QueryRowContext(t.Context(), `SELECT received_at FROM channel_webhook_queue WHERE event_id = '200'`).Scan(&hookAt); err != nil {
		t.Fatal(err)
	}
	// Order by the clock, not a sleep: the WeChat receipt must be in a later millisecond.
	eventually(t, "a later millisecond", func() (bool, any) { return time.Now().UnixMilli() > hookAt, hookAt })

	// When the owner writes on WeChat, and the older Telegram update is stored only afterwards.
	wx.batch("1", wxText(1, "owner", "newer wechat"))
	waitSend(t, "WeChat reply", func() []channelSend { return wxSends(t, wx) }, channelSend{Peer: "wechat:owner", Text: "echo: newer wechat"})
	close(fileGate)
	eventually(t, "stored Telegram webhook input", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE source_key = 'telegram:123:200'`).Scan(&n)
		return err == nil && n == 1, err
	})
	d.awaitIdle(t, main)

	// Then the implicit notification follows the newer WeChat receipt.
	d.setModel(t, "tool")
	d.send(t, main, `notify_user {"content":"after held webhook"}`)
	if got := waitNotifyRoutes(t, conn, "after held webhook"); !slices.Equal(got, []notifyRoute{{"wechat:owner", "bot1"}}) {
		t.Fatalf("routes=%+v, want the newer WeChat ingress", got)
	}
}
