package app_test

import (
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestAccountChannelViewsSeparateOriginalBotSettings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	owner, err := installationTokenForTest(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	if _, err := conn.ExecContext(ctx, `
		UPDATE bots SET shareable = 1 WHERE id = 'default';
		INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('default', '123456:telegram-fixture', '52694317');
		INSERT INTO feishu_settings (bot_id, app_id, app_secret, brand, owner_id)
		VALUES ('default', 'cli_fixture_owner', 'feishu-fixture', 'feishu', 'ou_fixture_owner');
	`); err != nil {
		t.Fatal(err)
	}
	claim := func(name string) (string, sqlc.AuthenticateUserRow) {
		t.Helper()
		code, err := account.Create(ctx, conn, "owner", name, "user")
		if err != nil {
			t.Fatal(err)
		}
		token, err := account.Claim(ctx, conn, code)
		if err != nil {
			t.Fatal(err)
		}
		user, err := account.Authenticate(ctx, q, token)
		if err != nil {
			t.Fatal(err)
		}
		return token, user
	}
	member, first := claim("Member")
	other, second := claim("Other")
	grant := account.Grant{Actor: "owner", User: first.ID, Kind: "bot", ID: "default"}
	for _, g := range []account.Grant{grant, {Actor: "owner", User: second.ID, Kind: "bot", ID: "default"}} {
		if err := g.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}
	workspace, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: first.ID, BotID: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO feishu_settings (bot_id, app_id, app_secret, brand, owner_id)
		VALUES (?, 'cli_fixture_member', 'member-fixture-secret', 'feishu', 'ou_fixture_member')`, workspace); err != nil {
		t.Fatal(err)
	}
	a, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	call := func(method, path, token, body string, status int) string {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, res.StatusCode, status)
		}
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		out := string(raw)
		for _, secret := range []string{"telegram-fixture", "feishu-fixture", "member-fixture-secret"} {
			if strings.Contains(out, secret) {
				t.Fatal("channel response contains a credential")
			}
		}
		return out
	}
	const channels = "/api/bots/default/channels"
	const targets = "/api/bots/default/notification-targets"
	if body := call("GET", channels, owner, "", 200); !strings.Contains(body, "52694317") || !strings.Contains(body, "cli_fixture_owner") {
		t.Fatal("existing settings are missing from the original account")
	}
	if body := call("GET", targets, owner, "", 200); !strings.Contains(body, "ou_fixture_owner") {
		t.Fatal("existing paired address is missing from the original account")
	}

	const targetID = "cli_fixture_owner/feishu:ou_fixture_owner"
	const targetBody = `{"targetId":"` + targetID + `"}`
	call("PUT", targets, owner, targetBody, 200)
	checkPrimary := func(want string) {
		t.Helper()
		var view api.NotificationTargets
		if err := json.Unmarshal([]byte(call("GET", targets, owner, "", 200)), &view); err != nil {
			t.Fatal(err)
		}
		if view.PrimaryID != want {
			t.Fatalf("primary destination = %q, want %q", view.PrimaryID, want)
		}
	}
	for _, token := range []string{member, other} {
		call("PUT", targets, token, targetBody, 404)
		call("PUT", targets, token, `{"targetId":""}`, 200)
		for _, path := range []string{channels, channels + "/feishu", targets} {
			body := call("GET", path, token, "", 200)
			if strings.Contains(body, "52694317") || strings.Contains(body, "cli_fixture_owner") || strings.Contains(body, "ou_fixture_owner") {
				t.Fatal("shared Bot channel response contains another account's configuration")
			}
		}
	}
	checkPrimary(targetID)
	const memberTarget = "cli_fixture_member/feishu:ou_fixture_member"
	const memberTargetBody = `{"targetId":"` + memberTarget + `"}`
	call("PUT", targets, member, memberTargetBody, 200)
	if body := call("GET", targets, member, "", 200); !strings.Contains(body, `"primaryId":"`+memberTarget+`"`) {
		t.Fatal("the member cannot read their workspace default")
	}
	for _, token := range []string{owner, other} {
		for _, path := range []string{channels, channels + "/feishu", targets} {
			if body := call("GET", path, token, "", 200); strings.Contains(body, "cli_fixture_member") {
				t.Fatal("a foreign account can read private Feishu settings")
			}
		}
		call("PUT", targets, token, memberTargetBody, 404)
	}
	call("PUT", targets, owner, `{"targetId":""}`, 200)
	checkPrimary("")
	for _, token := range []string{member, other} {
		call("PUT", "/api/telegram/manager", token, `{"token":"manager-fixture"}`, 403)
		call("POST", channels+"/telegram/managed", token, "", 403)
		call("GET", channels+"/telegram/managed/fixture", token, "", 403)
		call("DELETE", channels+"/telegram/managed/fixture", token, "", 403)
	}
	call("GET", "/api/bots/"+first.DefaultBotID+"/channels", owner, "", 404)
	if err := grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	call("GET", channels, member, "", 404)
}

func TestAccountTelegramUsesPrivateModelAndRejectsLateReply(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	owner, err := installationTokenForTest(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	claim := func(name string) (string, string) {
		t.Helper()
		code, err := account.Create(ctx, conn, "owner", name, "user")
		if err != nil {
			t.Fatal(err)
		}
		token, err := account.Claim(ctx, conn, code)
		if err != nil {
			t.Fatal(err)
		}
		user, err := account.Authenticate(ctx, q, token)
		if err != nil {
			t.Fatal(err)
		}
		return token, user.ID
	}
	member, memberID := claim("Member")
	other, otherID := claim("Other")

	type plan struct {
		answer  string
		tool    bool
		entered chan struct{}
		wait    chan struct{}
	}
	plans := make(chan plan, 1)
	approvalLinks := make(chan string, 1)
	approvalLink := regexp.MustCompile(`/channel-approvals/[A-Za-z0-9_-]+`)
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer account-telegram-fixture" {
			t.Error("channel used another account's credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var input struct {
			Messages []struct {
				Role    string         `json:"role"`
				Content jsontext.Value `json:"content"`
			} `json:"messages"`
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(raw, &input) != nil || len(input.Messages) == 0 {
			t.Error("channel sent an invalid model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := input.Messages[len(input.Messages)-1]
		if last.Role == "tool" {
			if strings.Contains(string(last.Content), "Deferred matches") {
				sseToolCall(w, "review-channel", "channel_request_change", `{"operation":"disconnect","target":"telegram"}`)
				return
			}
			link := approvalLink.Find(last.Content)
			if len(link) == 0 {
				t.Error("the channel tool did not return a confirmation link")
			} else {
				approvalLinks <- string(link)
			}
			sseAssistantText(w, "Review requested.")
			return
		}
		select {
		case p := <-plans:
			if p.tool {
				sseToolCall(w, "search-channel", "tool_search", `{"query":"channel_request_change"}`)
				return
			}
			if p.entered != nil {
				close(p.entered)
				select {
				case <-p.wait:
				case <-r.Context().Done():
					return
				}
			}
			sseAssistantText(w, p.answer)
		case <-r.Context().Done():
		}
	}))
	defer model.Close()
	if _, err := conn.ExecContext(ctx, `
		UPDATE bots SET shareable = 1 WHERE id = 'default';
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable)
		VALUES ('channel-provider','Channel provider','openai-completions','member-channel-model',?,'account-telegram-fixture',1,1);
	`, model.URL); err != nil {
		t.Fatal(err)
	}
	botGrant := account.Grant{Actor: "owner", User: memberID, Kind: "bot", ID: "default"}
	providerGrant := account.Grant{Actor: "owner", User: memberID, Kind: "provider", ID: "channel-provider"}
	for _, g := range []account.Grant{botGrant, providerGrant, {Actor: "owner", User: otherID, Kind: "bot", ID: "default"}} {
		if err := g.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}
	fake := newFakeTelegram(t)
	lark := newFakeFeishu(t)
	wx := newFakeWechat(t)
	registrar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		if r.Form.Get("action") == "begin" {
			_, _ = w.Write([]byte(`{"device_code":"test-device","verification_uri_complete":"https://accounts.feishu.cn/verify","interval":1,"expires_in":300}`))
			return
		}
		_, _ = w.Write([]byte(`{"client_id":"app","client_secret":"fixture-only","user_info":{"open_id":"creator","tenant_brand":"feishu"}}`))
	}))
	defer registrar.Close()
	a, err := app.Start(ctx, app.Config{
		DataDir: dir, Home: t.TempDir(), TelegramAPIURL: fake.srv.URL,
		AccountProviderTransport: model.Client().Transport,
		FeishuAPIURL:             lark.server.URL, FeishuAccountsURL: registrar.URL,
		WechatAPIURL: wx.srv.URL, WechatHTTPClient: wx.srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	call := func(method, path, token, body string, status int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(path, "/channel-approvals/") {
			if token != "" {
				req.AddCookie(&http.Cookie{Name: "dex_session", Value: token})
			}
			if method == "POST" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
		}
		if path == telegramHook {
			req.Header.Set("X-Telegram-Bot-Api-Secret-Token", token)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, res.StatusCode, status)
		}
		return string(raw)
	}
	const base = "/api/bots/default"
	const settings = base + "/channels/telegram"
	const secret = "member-telegram-hook"
	var main api.Session
	if err := json.Unmarshal([]byte(call("GET", base+"/sessions/main", member, "", 200)), &main); err != nil {
		t.Fatal(err)
	}
	call("PUT", fmt.Sprintf("%s/sessions/%d/settings", base, main.Id), member,
		`{"provider":"channel-provider","modelId":"member-channel-model"}`, 200)
	save := func() {
		t.Helper()
		call("PUT", settings, member, `{"token":"`+fakeToken+`","allowedUsers":[42],"transport":"webhook","webhook":{"url":"https://hooks.example.test`+
			telegramHook+`","secretToken":"`+secret+`"}}`, 200)
	}
	save()
	fake.nextEvent(t, "setWebhook")
	assertPrivateCredential := func(query, presented string) {
		t.Helper()
		var value string
		if err := conn.QueryRowContext(ctx, query, memberID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		if value == "" || strings.Contains(value, presented) {
			t.Fatal("the channel settings stored a credential in plaintext")
		}
	}
	assertPrivateCredential(`SELECT t.token FROM telegram_settings t JOIN bot_workspaces w ON w.runtime_id=t.bot_id WHERE w.user_id=?`, fakeToken)
	assertPrivateCredential(`SELECT t.webhook_secret FROM telegram_settings t JOIN bot_workspaces w ON w.runtime_id=t.bot_id WHERE w.user_id=?`, secret)
	for _, token := range []string{owner, other} {
		if body := call("GET", base+"/channels", token, "", 200); strings.Contains(body, secret) || strings.Contains(body, `"botId":"123"`) {
			t.Fatal("foreign workspace read the member platform")
		}
		// Deleting an unconfigured workspace is idempotent and must not affect the member's channel.
		call("DELETE", settings, token, "", 200)
	}
	if body := call("GET", base+"/channels", member, "", 200); !strings.Contains(body, `"botId":"123"`) {
		t.Fatal("foreign workspace delete affected the member Telegram channel")
	}
	post := func(id int64, text, key string, status int) {
		t.Helper()
		call("POST", telegramHook, key, string(telegramHookMessage(t, id, 42, text)), status)
	}
	post(100, "forged update", "wrong", 401)
	plans <- plan{answer: "visible channel answer"}
	post(101, "first private channel turn", secret, 200)
	eventually(t, "channel receipt and reply", func() (bool, any) {
		var status, reason, outbox, sendError string
		var queueDone bool
		err := conn.QueryRowContext(ctx, `
			SELECT coalesce(s.status, ''), coalesce(s.reason, ''), coalesce(o.status, ''), coalesce(o.error, ''), w.payload IS NULL
			FROM channel_webhook_queue w
			LEFT JOIN submissions s ON s.user_id=? AND s.source_key='telegram:123:101'
			LEFT JOIN outbox_messages o ON o.source_submission_id=s.id
			WHERE w.event_id='101'`, memberID).Scan(&status, &reason, &outbox, &sendError, &queueDone)
		return err == nil && status == "done" && (outbox == "pending" || outbox == "sent"),
			[]any{status, reason, outbox, sendError, queueDone, err}
	})
	waitTaskChannelText(t, fake, "visible channel answer")

	for i, g := range []account.Grant{botGrant, providerGrant} {
		id := int64(102 + i)
		p := plan{answer: "obsolete channel answer", entered: make(chan struct{}), wait: make(chan struct{})}
		plans <- p
		post(id, "old queued channel turn", secret, 200)
		select {
		case <-p.entered:
		case <-time.After(20 * time.Second):
			t.Fatal("the model did not start")
		}
		for _, allow := range []bool{false, true} {
			call("PUT", "/api/settings/users/grants", owner,
				fmt.Sprintf(`{"userId":%q,"kind":%q,"resourceId":%q,"allow":%t}`, memberID, g.Kind, g.ID, allow), 204)
		}
		close(p.wait)
		eventually(t, "obsolete channel receipt settled without a reply", func() (bool, any) {
			var status, reason string
			var answer sql.NullString
			var replies int
			err := conn.QueryRowContext(ctx, `
				SELECT s.status, coalesce(s.reason, ''), s.answer,
					(SELECT count(*) FROM outbox_messages o WHERE o.source_submission_id = s.id)
				FROM submissions s WHERE s.user_id = ? AND s.source_key = ?`, memberID, fmt.Sprintf("telegram:123:%d", id)).
				Scan(&status, &reason, &answer, &replies)
			return err == nil && status == "unanswered" && reason == account.ErrDenied.Error() && !answer.Valid && replies == 0,
				[]any{status, reason, answer.Valid, replies, err}
		})
		if g.Kind == "bot" {
			post(110, "revoked transport", secret, 404)
			save()
			fake.nextEvent(t, "setWebhook")
		}
	}
	plans <- plan{answer: "fresh channel answer"}
	post(112, "fresh private channel turn", secret, 200)
	waitTaskChannelText(t, fake, "fresh channel answer")
	call("PUT", settings, member, `{"token":"`+fakeToken+`","allowedUsers":[],"transport":"webhook","webhook":{"url":"https://hooks.example.test`+
		telegramHook+`","secretToken":"`+secret+`"}}`, 200)
	fake.nextEvent(t, "setWebhook")
	var pairing struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(call("POST", settings+"/pairing", member, "", 200)), &pairing); err != nil || pairing.URL == "" {
		t.Fatalf("Telegram pairing response is incomplete: %v", err)
	}
	link, err := url.Parse(pairing.URL)
	if err != nil || link.Query().Get("start") == "" {
		t.Fatal("Telegram pairing link lacks a code")
	}
	post(113, "/start "+link.Query().Get("start"), secret, 200)
	eventually(t, "private Telegram pairing was consumed", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(ctx, `SELECT count(*) FROM telegram_settings t
			JOIN bot_workspaces w ON w.runtime_id=t.bot_id WHERE w.user_id=? AND t.pairing_code=''`, memberID).Scan(&n)
		return err == nil && n == 1, err
	})
	plans <- plan{tool: true}
	post(114, "request channel disconnect approval", secret, 200)
	var approval string
	select {
	case approval = <-approvalLinks:
	case <-time.After(30 * time.Second):
		t.Fatal("the model did not return a channel approval")
	}
	for _, token := range []string{owner, other} {
		call("GET", approval, token, "", 404)
		call("POST", approval, token, "confirm=yes", 404)
	}
	call("GET", approval, "", "", 401)
	call("GET", approval, member, "", 200)
	waitTaskChannelText(t, fake, "Review requested.")
	call("POST", approval, member, "confirm=yes", 200)
	post(115, "disconnected transport", secret, 404)
	save()
	fake.nextEvent(t, "setWebhook")
	call("DELETE", settings, member, "", 200)
	post(116, "deleted transport", secret, 404)

	const feishuPath = base + "/channels/feishu"
	registration := feishuPath + "/registration"
	var registered struct {
		Session string `json:"session"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal([]byte(call("POST", registration, member, `{"brand":"feishu"}`, 200)), &registered); err != nil || registered.Session == "" {
		t.Fatalf("Feishu registration did not return a session: %v", err)
	}
	pollBody := fmt.Sprintf(`{"session":%q}`, registered.Session)
	for _, token := range []string{owner, other} {
		call("POST", registration+"/poll", token, pollBody, 404)
		call("DELETE", feishuPath, token, "", 200)
	}
	eventually(t, "private Feishu registration", func() (bool, any) {
		err := json.Unmarshal([]byte(call("POST", registration+"/poll", member, pollBody, 200)), &registered)
		return err == nil && registered.Status == "created", registered.Status
	})
	plans <- plan{answer: "Feishu WebSocket private answer"}
	lark.text(t, "private-ws", "creator", "p2p", "Feishu WebSocket private question")
	lark.waitReply(t, "Feishu WebSocket private answer")
	call("PUT", feishuPath, member, `{"appId":"app","brand":"feishu","transport":"webhook","webhook":{"verificationToken":"fixture-verification"}}`, 200)
	payload := string(feishuHookText(t, "private-hook", "creator", "p2p", "fixture-verification", "private Feishu callback"))
	call("POST", feishuHook, "", string(feishuHookText(t, "forged", "creator", "p2p", "incorrect", "invalid Feishu callback")), 401)
	plans <- plan{answer: "Feishu callback private answer"}
	call("POST", feishuHook, "", payload, 200)
	lark.waitReply(t, "Feishu callback private answer")
	assertPrivateCredential(`SELECT f.app_secret FROM feishu_settings f JOIN bot_workspaces w ON w.runtime_id=f.bot_id WHERE w.user_id=?`, "fixture-only")
	assertPrivateCredential(`SELECT f.verification_token FROM feishu_settings f JOIN bot_workspaces w ON w.runtime_id=f.bot_id WHERE w.user_id=?`, "fixture-verification")
	call("DELETE", feishuPath, member, "", 200)
	call("POST", feishuHook, "", payload, 404)

	const wxPath = base + "/channels/wechat"
	var login wechatLogin
	if err := json.Unmarshal([]byte(call("POST", wxPath+"/login", member, "", 200)), &login); err != nil || login.ID == "" {
		t.Fatalf("WeChat did not return a login: %v", err)
	}
	poll := wxPath + "/login/" + login.ID + "/poll"
	for _, token := range []string{owner, other} {
		call("POST", poll, token, "{}", 404)
		call("DELETE", wxPath, token, "", 200)
	}
	if err := json.Unmarshal([]byte(call("POST", poll, member, "{}", 200)), &login); err != nil || login.Status != "confirmed" {
		t.Fatalf("WeChat confirmation failed: %v", err)
	}
	plans <- plan{answer: "WeChat private answer"}
	wx.batch("private-wechat", wxText(901, "owner", "private WeChat question"))
	if reply := wx.next(t); wxSentText(reply) != "WeChat private answer" || reply.Msg.To != "owner" {
		t.Fatal("WeChat reply did not reach the paired account")
	}
	assertPrivateCredential(`SELECT x.token FROM wechat_settings x JOIN bot_workspaces w ON w.runtime_id=x.bot_id WHERE w.user_id=?`, "wechat-secret")
	call("DELETE", wxPath, member, "", 200)
	var foreign int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM account_channel_inputs i
		JOIN submissions s ON s.id=i.submission_id WHERE s.user_id<>?`, memberID).Scan(&foreign); err != nil || foreign != 0 {
		t.Fatalf("channel receipts entered another user's workspace: count=%d, error=%v", foreign, err)
	}
}
