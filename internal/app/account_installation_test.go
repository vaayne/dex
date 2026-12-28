package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := app.Config{DataDir: dir, Home: t.TempDir()}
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
	request := func(method, path, token string, input any, want int, output any) {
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
	request(http.MethodPost, "/api/session", "", map[string]string{"token": stored}, http.StatusNoContent, nil)

	// Then recovery revokes the original token, including after a restart.
	var recovery struct{ RecoveryCode string }
	request(http.MethodPost, "/api/session/recovery-code", stored, nil, http.StatusOK, &recovery)
	var recovered struct{ Token string }
	request(http.MethodPost, "/api/recover", "", map[string]string{"recoveryCode": recovery.RecoveryCode}, http.StatusOK, &recovered)
	request(http.MethodGet, users, stored, nil, http.StatusUnauthorized, nil)
	stop()
	srv, stop = start()
	request(http.MethodGet, users, stored, nil, http.StatusUnauthorized, nil)
	if token, err := service.StoredToken(ctx, dir); err != nil || token != "" {
		t.Fatalf("the revoked installation credential remained on disk: %v", err)
	}
	request(http.MethodGet, users, recovered.Token, nil, http.StatusOK, nil)
}
