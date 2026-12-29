package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/host/service"
	"github.com/vaayne/dex/internal/settings"
)

func TestUserUsesTheExistingAccessTokenAsTheInitialAdministrator(t *testing.T) {
	t.Parallel()
	ctx, dir := t.Context(), t.TempDir()

	// Given a data directory with a token from dex token and no account credentials.
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := settings.New(conn, nil, nil, nil).AccessToken(ctx)
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('default','Dex','','',1);
		INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES (9,'default','main',1);
		INSERT INTO submissions(id,session_id,user_id,content,source_key,origin,source,status,created_at)
		VALUES ('01700000-0000-7000-8000-000000000009',9,'owner','Message queued before upgrade','01700000-0000-7000-8000-000000000009','web','user','pending',2);
	`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := app.Config{DataDir: dir, Home: t.TempDir(), Version: "test"}
	start := func() (*httptest.Server, func()) {
		t.Helper()
		instance, err := app.Start(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(instance.Handler())
		return srv, func() { //nolint:contextcheck // Close owns and joins the server lifetime.
			srv.Close()
			if err := instance.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	srv, stop := start()
	defer func() { stop() }()
	request := func(method, path, token string, input any, want int, output any, cookies ...*http.Cookie) []*http.Cookie {
		t.Helper()
		var raw []byte
		if input != nil {
			var err error
			raw, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, path, res.StatusCode, want, body)
		}
		if output != nil {
			if err := json.NewDecoder(res.Body).Decode(output); err != nil {
				t.Fatal(err)
			}
		}
		return res.Cookies()
	}

	// When Dex starts, the credential identifies the original administrator.
	const users = "/api/settings/users"
	request(http.MethodGet, users, "", nil, http.StatusUnauthorized, nil)
	var directory struct {
		Users []struct{ ID, Role string }
	}
	request(http.MethodGet, users, stored, nil, http.StatusOK, &directory)
	if len(directory.Users) != 1 || directory.Users[0].ID != "owner" || directory.Users[0].Role != "admin" {
		t.Fatalf("unexpected initial directory: %#v", directory.Users)
	}
	device := request(http.MethodPost, "/api/session", "", map[string]string{"token": stored}, http.StatusNoContent, nil)
	request(http.MethodGet, users, "", nil, http.StatusOK, nil, device...)

	// The old Web input appears as a failed input and never starts a turn.
	checkHistory := func(token string) {
		t.Helper()
		var page struct {
			Items []struct{ Text, Reason string }
		}
		request(http.MethodGet, "/api/bots/default/sessions/9/history?before=9223372036854775807", token, nil, http.StatusOK, &page)
		if len(page.Items) != 2 || page.Items[0].Text != "Message queued before upgrade" ||
			page.Items[1].Reason != "resource access denied" {
			t.Fatalf("unexpected upgraded history: %+v", page.Items)
		}
	}
	checkHistory(stored)
	request(http.MethodPost, "/api/bots/default/sessions/9/messages", stored,
		map[string]string{"id": "01700000-0000-7000-8000-000000000009", "text": "Message queued before upgrade"}, http.StatusConflict, nil)

	// Then recovery revokes the original token, including after a restart.
	var recovery struct{ RecoveryCode string }
	request(http.MethodPost, "/api/session/recovery-code", stored, nil, http.StatusOK, &recovery)
	var recovered struct{ Token string }
	request(http.MethodPost, "/api/recover", "", map[string]string{"recoveryCode": recovery.RecoveryCode}, http.StatusOK, &recovered)
	request(http.MethodGet, users, stored, nil, http.StatusUnauthorized, nil)
	stop()
	srv, stop = start()
	request(http.MethodGet, users, stored, nil, http.StatusUnauthorized, nil)
	request(http.MethodGet, users, "", nil, http.StatusUnauthorized, nil, device...)
	host, port, ok := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	if !ok {
		t.Fatal("test service address has no port")
	}
	listenPort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	cfgService := service.Config{Host: host, Port: listenPort, DataDir: dir}
	health, err := service.Probe(ctx, cfgService)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Ready(ctx, cfgService, health.Version); err != nil {
		t.Fatal(err)
	}
	if token, err := service.StoredToken(ctx, dir); err != nil || token == "" || token == stored || token == recovered.Token {
		t.Fatalf("expected a separate replacement installation credential: %v", err)
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		req, err := service.Request(ctx, cfgService, method, "/api/maintenance")
		if err != nil {
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s maintenance: HTTP %d", method, res.StatusCode)
		}
	}
	request(http.MethodGet, users, recovered.Token, nil, http.StatusOK, nil)
	checkHistory(recovered.Token)
}
