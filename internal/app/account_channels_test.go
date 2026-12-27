package app_test

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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
	owner, err := account.Initialize(ctx, dir, confirmTestRecovery)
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
	a, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(), AccountMode: true})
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
		for _, secret := range []string{"telegram-fixture", "feishu-fixture"} {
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
	call("PUT", targets, owner, `{"targetId":""}`, 200)
	checkPrimary("")
	for _, token := range []string{owner, member, other} {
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
