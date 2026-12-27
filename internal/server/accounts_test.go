package server_test

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/server"
)

func TestUserManagementRejectsLegacyAndNonAdminAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	admin, err := account.Create(ctx, conn, "owner", "Admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(server.Config{AccountDB: conn, Token: "legacy"}))
	defer srv.Close()
	call := func(token, method, path, body string, want int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d", method, path, res.StatusCode)
		}
		if out != nil {
			if err = json.UnmarshalRead(res.Body, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const path = "/api/settings/users"
	call("legacy", http.MethodGet, path, "", http.StatusUnauthorized, nil)
	var created struct {
		Token string `json:"token"`
	}
	call(admin, http.MethodPost, path, `{"name":"Member","role":"user"}`, http.StatusCreated, &created)
	call(created.Token, http.MethodGet, path, "", http.StatusForbidden, nil)
	member, err := account.Authenticate(ctx, sqlc.New(conn), created.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, "UPDATE bots SET shareable=1 WHERE owner_id=?", member.ID); err != nil {
		t.Fatal(err)
	}
	var directory api.UserDirectory
	call(admin, http.MethodGet, path, "", http.StatusOK, &directory)
	if len(directory.Resources) != 1 || directory.Resources[0].Id != member.DefaultBotID {
		t.Fatalf("unexpected resource directory: %v", directory.Resources)
	}
	body := `{"userId":"owner","kind":"bot","resourceId":"` + member.DefaultBotID + `","allow":true}`
	call(created.Token, http.MethodPut, path+"/grants", body, http.StatusForbidden, nil)
	call(admin, http.MethodPut, path+"/grants", body, http.StatusNoContent, nil)
	call(admin, http.MethodPut, path+"/grants", strings.Replace(body, "true", "false", 1), http.StatusNoContent, nil)
	for _, blocked := range []string{"/api/settings", "/api/bots", "/api/tasks", "/api/../api/bots", "/install-machine.sh", "/hooks/events/a"} {
		call(admin, http.MethodGet, blocked, "", http.StatusForbidden, nil)
	}
}
