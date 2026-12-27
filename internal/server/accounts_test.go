package server_test

import (
	"encoding/json/v2"
	"fmt"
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
	root := t.TempDir()
	sessions := account.NewChats(conn, root)
	defer sessions.Close(ctx)
	srv := httptest.NewServer(server.New(server.Config{AccountDB: conn, AccountChat: sessions.For, Token: "legacy"}))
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
	const sharing = "/api/settings/sharing"
	share := `{"kind":"bot","id":"` + member.DefaultBotID + `","shareable":true}`
	call(admin, http.MethodPut, sharing, share, http.StatusForbidden, nil)
	call(created.Token, http.MethodPut, sharing, share, http.StatusNoContent, nil)
	call(created.Token, http.MethodPost, "/api/bots/"+member.DefaultBotID+"/archive", "", http.StatusForbidden, nil)
	var added api.Bot
	call(created.Token, http.MethodPost, "/api/bots", `{"name":"Personal"}`, http.StatusCreated, &added)
	call(admin, http.MethodPut, "/api/bots/"+added.ID, `{"name":"Edited"}`, http.StatusNotFound, nil)
	call(created.Token, http.MethodPost, "/api/bots/"+added.ID+"/archive", "", http.StatusNoContent, nil)
	const provider = "/api/settings/providers/saved"
	const payload = `{"api":"openai-completions","baseUrl":"https://example.com","models":["one"],"name":"Same"}`
	call(created.Token, http.MethodPut, provider, payload, http.StatusOK, nil)
	call(admin, http.MethodPut, provider, payload, http.StatusNotFound, nil)
	call(admin, http.MethodPut, "/api/settings/providers/another", payload, http.StatusOK, nil)
	var owned api.Settings
	call(admin, http.MethodGet, "/api/settings", "", http.StatusOK, &owned)
	if len(owned.Providers) != 1 || owned.Providers[0].Id != "another" {
		t.Fatal("provider ownership")
	}
	call(created.Token, http.MethodPost, "/api/settings/runners", `{"id":"machine","kind":"runner","name":"Machine"}`, http.StatusCreated, nil)
	call(admin, http.MethodPut, "/api/settings/runners/machine", `{"kind":"runner","name":"Other"}`, http.StatusNotFound, nil)
	var directory api.UserDirectory
	call(admin, http.MethodGet, path, "", http.StatusOK, &directory)
	if len(directory.Resources) != 1 || directory.Resources[0].Id != member.DefaultBotID {
		t.Fatalf("unexpected resource directory: %v", directory.Resources)
	}
	actor, err := account.Authenticate(ctx, sqlc.New(conn), admin)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/bots/" + member.DefaultBotID + "/sessions/"
	var personal, shared api.Session
	call(created.Token, http.MethodGet, base+"main", "", http.StatusOK, &personal)
	call(admin, http.MethodGet, base+"main", "", http.StatusNotFound, nil)
	body := `{"userId":"` + actor.ID + `","kind":"bot","resourceId":"` + member.DefaultBotID + `","allow":true}`
	call(created.Token, http.MethodPut, path+"/grants", body, http.StatusForbidden, nil)
	call(admin, http.MethodPut, path+"/grants", body, http.StatusNoContent, nil)
	call(admin, http.MethodGet, base+"main", "", http.StatusOK, &shared)
	if shared.Id == personal.Id || shared.Id == 0 || personal.Id == 0 {
		t.Fatal("shared Main was not isolated")
	}
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/history?before=100", base, personal.Id), "", http.StatusNotFound, nil)
	call(admin, http.MethodPut, path+"/grants", strings.Replace(body, "true", "false", 1), http.StatusNoContent, nil)
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/history?before=100", base, shared.Id), "", http.StatusOK, nil)
	call(admin, http.MethodPost, fmt.Sprintf("%s%d/messages", base, shared.Id), `{"text":"after revoke"}`, http.StatusForbidden, nil)
	call(admin, http.MethodPut, path+"/grants", body, http.StatusNoContent, nil)
	call(created.Token, http.MethodPut, sharing, strings.Replace(share, "true", "false", 1), http.StatusNoContent, nil)
	call(created.Token, http.MethodPut, sharing, share, http.StatusNoContent, nil)
	call(admin, http.MethodGet, base+"main", "", http.StatusOK, &shared)
	if shared.ReadOnly == nil || !*shared.ReadOnly {
		t.Fatal("old grant recovered after sharing again")
	}
	for _, blocked := range []string{"/api/settings/preview", "/api/tasks", "/api/../api/bots", "/install-machine.sh", "/hooks/events/a"} {
		call(admin, http.MethodGet, blocked, "", http.StatusForbidden, nil)
	}
}
