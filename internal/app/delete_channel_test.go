package app_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/dbtest"
)

func TestUserBotDeletionInvalidatesInflightWechatLogin(t *testing.T) {
	const platform = "wechat"
	t.Parallel()
	for _, mode := range []string{"approval", "committed", "switch"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Given a WeChat login whose QR status poll waits at the remote service.
			f := newFakeWechat(t)
			hold := &holdQR{entered: make(chan struct{}), release: make(chan struct{})}
			f.holdQR.Store(hold)
			released := false
			release := func() {
				if !released {
					released = true
					close(hold.release)
				}
			}
			defer release()
			d := startWechat(t, f, t.TempDir())
			bot := d.createCoder(t)
			prefix := "/api/bots/" + bot.ID
			var login wechatLogin
			d.must(t, http.MethodPost, prefix+"/channels/wechat/login", nil, &login)
			type result struct {
				status int
				body   string
			}
			done := make(chan result, 1)
			go func() {
				status, body := d.call(t, http.MethodPost, prefix+"/channels/wechat/login/"+login.ID+"/poll", map[string]string{})
				done <- result{status, body}
			}()
			waitSignal(t, hold.entered, "the QR poll reaches the remote service")
			// When the owner deletes the Bot or switches Main during the remote request.
			if mode == "switch" {
				var project struct {
					MainSessionID int64 `json:"mainSessionId"`
				}
				d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &project, 201)
				d.must(t, "PUT", "/api/bots/"+bot.ID+"/channels", map[string]any{"platform": platform, "targetSessionId": project.MainSessionID}, nil, 204)
			} else if mode == "approval" {
				deleteCoder(t, d)
			} else if err := dbtest.DeleteBot(t.Context(), sessionDB(t, d), bot.ID); err != nil {
				t.Fatal(err)
			}
			release()
			got := <-done
			// Then the poll is refused, no credentials are saved, and no channel starts.
			if got.status == http.StatusOK {
				t.Fatalf("the login finished after the change: %s", got.body)
			}
			if _, body := d.call(t, http.MethodGet, prefix+"/channels", nil); strings.Contains(body, `"owner":"owner"`) {
				t.Fatalf("the login saved credentials after the change: %s", body)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, req := range f.requests {
				if req.Path == "/ilink/bot/getupdates" {
					t.Fatal("a stale registration started a WeChat channel")
				}
			}
		})
	}
}

func TestUserBotDeletionInvalidatesInflightFeishuRegistration(t *testing.T) {
	const platform = "feishu"
	t.Parallel()
	for _, mode := range []string{"approval", "committed", "switch"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Given a Feishu registration whose device poll waits at the accounts service.
			f := newFakeFeishu(t)
			entered, release := make(chan struct{}), make(chan struct{})
			released := false
			unblock := func() {
				if !released {
					released = true
					close(release)
				}
			}
			accounts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Form.Get("action") == "begin" {
					_, _ = w.Write([]byte(`{"device_code":"device","verification_uri_complete":"https://accounts.feishu.cn/verify","interval":1,"expires_in":300}`))
					return
				}
				select {
				case <-entered:
				default:
					close(entered)
				}
				<-release
				_, _ = w.Write([]byte(`{"client_id":"qr-app","client_secret":"private-secret","user_info":{"open_id":"creator","tenant_brand":"feishu"}}`))
			}))
			defer func() { unblock(); accounts.Close() }()
			d := startDexWith(t, app.Config{DataDir: t.TempDir(), FeishuAPIURL: f.server.URL, FeishuAccountsURL: accounts.URL})
			d.setModel(t, "echo")
			bot := d.createCoder(t)
			prefix := "/api/bots/" + bot.ID + "/channels/feishu/registration"
			var setup struct {
				Session string `json:"session"`
			}
			d.must(t, http.MethodPost, prefix, map[string]string{"brand": "feishu"}, &setup)
			type result struct {
				status int
				body   string
			}
			done := make(chan result, 1)
			go func() {
				ticker := time.NewTicker(50 * time.Millisecond)
				defer ticker.Stop()
				for {
					status, body := d.call(t, http.MethodPost, prefix+"/poll", map[string]string{"session": setup.Session})
					if status != http.StatusOK || !strings.Contains(body, `"status":"pending"`) {
						done <- result{status, body}
						return
					}
					select {
					case <-t.Context().Done():
						return
					case <-ticker.C:
					}
				}
			}()
			waitSignal(t, entered, "the device poll reaches the accounts service")
			// When the owner deletes the Bot or switches Main during the remote request.
			if mode == "switch" {
				var project struct {
					MainSessionID int64 `json:"mainSessionId"`
				}
				d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &project, 201)
				d.must(t, "PUT", "/api/bots/"+bot.ID+"/channels", map[string]any{"platform": platform, "targetSessionId": project.MainSessionID}, nil, 204)
			} else if mode == "approval" {
				deleteCoder(t, d)
			} else if err := dbtest.DeleteBot(t.Context(), sessionDB(t, d), bot.ID); err != nil {
				t.Fatal(err)
			}
			unblock()
			got := <-done
			// Then the poll is refused, no credentials are saved, and no channel starts.
			if got.status == http.StatusOK {
				t.Fatalf("the registration finished after the change: %s", got.body)
			}
			if _, body := d.call(t, http.MethodGet, "/api/bots/"+bot.ID+"/channels", nil); strings.Contains(body, "qr-app") {
				t.Fatalf("the registration saved credentials after the change: %s", body)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.startupRequests != 0 {
				t.Fatal("a stale registration started a Feishu channel")
			}
		})
	}
}
