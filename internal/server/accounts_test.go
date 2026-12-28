package server_test

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/host/sysops"
	"github.com/vaayne/dex/internal/server"
	"github.com/vaayne/dex/internal/session"
)

func TestUserManagementRejectsLegacyAndNonAdminAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	admin, err := sqlc.New(conn).GetAccessToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sessions := account.NewChats(ctx, conn, root, nil, nil)
	defer sessions.Close(ctx)
	system := sysops.New(sysops.Config{DB: conn, DataDir: root})
	t.Cleanup(system.Close)
	srv := httptest.NewServer(server.New(server.Config{AccountDB: conn, AccountChat: sessions.For, Sessions: session.New(conn, nil, nil, nil, nil), System: system}))
	defer srv.Close()
	call := func(token, method, path, body string, want int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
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
			t.Errorf("%s %s: got %d, want %d", method, path, res.StatusCode, want)
			return
		}
		if out != nil {
			if err = json.UnmarshalRead(res.Body, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const path = "/api/settings/users"
	call("legacy", http.MethodGet, path, "", http.StatusUnauthorized, nil)
	call(admin, http.MethodPost, "/api/system/backup", "", http.StatusOK, nil)
	call(admin, http.MethodPatch, path+"/owner", `{"role":"user"}`, http.StatusForbidden, nil)
	call(admin, http.MethodPatch, path+"/owner", `{"disabled":true}`, http.StatusForbidden, nil)
	var invite struct {
		ClaimCode string `json:"claimCode"`
		Token     string `json:"token"`
	}
	var created struct {
		Token string `json:"token"`
	}
	call(admin, http.MethodPost, path, `{"name":"Member","role":"user"}`, http.StatusCreated, &invite)
	if invite.ClaimCode == "" || invite.Token != "" {
		t.Fatal("expected a claim code only")
	}
	call(invite.ClaimCode, http.MethodGet, "/api/bots", "", http.StatusUnauthorized, nil)
	call("", http.MethodPost, "/api/session", `{"token":"`+invite.ClaimCode+`"}`, http.StatusUnauthorized, nil)
	claim := `{"claimCode":"` + invite.ClaimCode + `"}`
	call(admin, http.MethodPost, "/api/claim", claim, http.StatusForbidden, nil)
	call("", http.MethodPost, "/api/claim", claim, http.StatusOK, &created)
	call("", http.MethodPost, "/api/claim", claim, http.StatusForbidden, nil)
	call(invite.ClaimCode, http.MethodGet, "/api/bots", "", http.StatusUnauthorized, nil)
	call(created.Token, http.MethodGet, path, "", http.StatusForbidden, nil)
	call(created.Token, http.MethodPost, "/api/system/backup", "", http.StatusForbidden, nil)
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
	ownBot := "/api/bots/" + member.DefaultBotID
	call(created.Token, http.MethodPut, ownBot, `{"name":"Member","provider":"saved","modelId":"one","fallbackProvider":"saved","fallbackModelId":"one"}`, http.StatusOK, nil)
	var inherited api.Bot
	call(created.Token, http.MethodPost, "/api/bots", `{"name":"Personal backup"}`, http.StatusCreated, &inherited)
	if inherited.FallbackProvider != "saved" || inherited.FallbackModelID != "one" {
		t.Fatalf("new personal Bot lost the default backup: %+v", inherited)
	}
	call(created.Token, http.MethodPost, "/api/bots/"+inherited.ID+"/archive", "", http.StatusNoContent, nil)
	call(admin, http.MethodPut, provider, payload, http.StatusNotFound, nil)
	call(admin, http.MethodPut, "/api/settings/providers/another", payload, http.StatusOK, nil)
	var owned api.Settings
	call(admin, http.MethodGet, "/api/settings", "", http.StatusOK, &owned)
	if len(owned.Providers) != 1 || owned.Providers[0].Id != "another" || owned.Providers[0].ModelCount == nil || *owned.Providers[0].ModelCount != 1 {
		t.Fatal("wrong provider ownership or model count")
	}
	const shareProvider = `{"kind":"provider","id":"saved","shareable":true}`
	const grantProvider = `{"userId":"owner","kind":"provider","resourceId":"saved","allow":true}`
	const moved = `{"api":"openai-completions","baseUrl":"https://other.invalid","models":["one"],"apiKey":"replacement-test"}`
	call(created.Token, http.MethodPut, sharing, shareProvider, http.StatusNoContent, nil)
	call(admin, http.MethodPut, path+"/grants", grantProvider, http.StatusNoContent, nil)
	call(created.Token, http.MethodPut, provider, moved, http.StatusConflict, nil)
	call(created.Token, http.MethodPut, provider, strings.Replace(payload, "openai-completions", "openai-responses", 1), http.StatusConflict, nil)
	call(created.Token, http.MethodPut, provider, strings.Replace(payload, "Same", "Renamed", 1), http.StatusOK, nil)
	call(admin, http.MethodPut, path+"/grants", strings.Replace(grantProvider, "true", "false", 1), http.StatusNoContent, nil)
	call(created.Token, http.MethodPut, provider, moved, http.StatusOK, nil)
	call(created.Token, http.MethodPut, sharing, strings.Replace(shareProvider, "true", "false", 1), http.StatusNoContent, nil)
	call(created.Token, http.MethodPost, "/api/settings/runners", `{"id":"machine","kind":"runner","name":"Machine"}`, http.StatusCreated, nil)
	call(admin, http.MethodPut, "/api/settings/runners/machine", `{"kind":"runner","name":"Other"}`, http.StatusNotFound, nil)
	const shareMachine = `{"kind":"runner","id":"machine","shareable":true}`
	call(created.Token, http.MethodPut, sharing, shareMachine, http.StatusNoContent, nil)
	call(admin, http.MethodPut, path+"/grants", `{"userId":"owner","kind":"runner","resourceId":"machine","allow":true}`, http.StatusConflict, nil)
	call(created.Token, http.MethodPut, sharing, strings.Replace(shareMachine, "true", "false", 1), http.StatusNoContent, nil)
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
	var file bytes.Buffer
	writer := multipart.NewWriter(&file)
	part, err := writer.CreateFormFile("file", "private.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write([]byte("member attachment")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	uploads := "/api/bots/" + member.DefaultBotID + "/uploads"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+uploads, &file)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+created.Token)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var attachment struct {
		ID string `json:"id"`
	}
	if err = json.UnmarshalRead(res.Body, &attachment); err != nil || res.StatusCode != http.StatusCreated || attachment.ID == "" {
		t.Fatalf("upload: %v %d", err, res.StatusCode)
	}
	call(created.Token, http.MethodGet, uploads+"/"+attachment.ID, "", http.StatusOK, nil)
	call(admin, http.MethodGet, uploads+"/"+attachment.ID, "", http.StatusNotFound, nil)
	if shared.Id == personal.Id || shared.Id == 0 || personal.Id == 0 {
		t.Fatal("shared Main was not isolated")
	}
	// Each user sees only their records, even with the same Bot and Prompt name.
	const prompts = "/api/settings/prompts"
	var prompt api.Prompt
	call(created.Token, http.MethodPost, prompts, `{"name":"review","body":"member prompt"}`, http.StatusCreated, &prompt)
	call(admin, http.MethodPost, prompts, `{"name":"review","body":"admin prompt"}`, http.StatusCreated, nil)
	call(admin, http.MethodGet, prompts+"/"+prompt.Id, "", http.StatusNotFound, nil)
	call(admin, http.MethodDelete, prompts+"/"+prompt.Id, "", http.StatusNotFound, nil)
	call(created.Token, http.MethodGet, prompts+"/"+prompt.Id, "", http.StatusOK, nil)
	var card api.TaskSummary
	call(created.Token, http.MethodPost, "/api/tasks", `{"assigneeBotId":"`+member.DefaultBotID+`","title":"Member only","note":"Private brief"}`, http.StatusCreated, &card)
	call(admin, http.MethodGet, "/api/tasks/"+card.Key, "", http.StatusNotFound, nil)
	call(admin, http.MethodGet, "/api/tasks/"+card.Id, "", http.StatusNotFound, nil)
	call(created.Token, http.MethodGet, "/api/tasks/"+card.Key, "", http.StatusOK, nil)
	var cards api.ListTasks200JSONResponse
	call(admin, http.MethodGet, "/api/tasks", "", http.StatusOK, &cards)
	if len(cards.Tasks) != 0 {
		t.Fatal("administrator can see private tasks")
	}
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/events", base, personal.Id), "", http.StatusNotFound, nil)
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/events", base, shared.Id), "", http.StatusOK, nil)
	call(admin, http.MethodPatch, fmt.Sprintf("%s%d/settings", base, shared.Id), `{"provider":"another","modelId":"one"}`, http.StatusOK, nil)
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/history?before=100", base, personal.Id), "", http.StatusNotFound, nil)
	call(invite.ClaimCode, http.MethodGet, fmt.Sprintf("%s%d/history?before=100", base, personal.Id), "", http.StatusUnauthorized, nil)
	call(admin, http.MethodPut, path+"/grants", strings.Replace(body, "true", "false", 1), http.StatusNoContent, nil)
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/history?before=100", base, shared.Id), "", http.StatusOK, nil)
	call(admin, http.MethodGet, fmt.Sprintf("%s%d/events", base, shared.Id), "", http.StatusOK, nil)
	call(admin, http.MethodPost, fmt.Sprintf("%s%d/messages", base, shared.Id), `{"id":"00000000-0000-4000-8000-000000000001","text":"after revoke"}`, http.StatusForbidden, nil)
	call(admin, http.MethodPut, path+"/grants", body, http.StatusNoContent, nil)
	call(created.Token, http.MethodPut, sharing, strings.Replace(share, "true", "false", 1), http.StatusNoContent, nil)
	call(created.Token, http.MethodPut, sharing, share, http.StatusNoContent, nil)
	call(admin, http.MethodGet, base+"main", "", http.StatusOK, &shared)
	if shared.ReadOnly == nil || !*shared.ReadOnly {
		t.Fatal("old grant recovered after sharing again")
	}
	// Credentials issued before an access change must no longer work.
	var proof struct {
		RecoveryCode string `json:"recoveryCode"`
	}
	call(created.Token, http.MethodPost, "/api/session/recovery-code", "", http.StatusOK, &proof)
	recovery := fmt.Sprintf(`{"recoveryCode":%q}`, proof.RecoveryCode)
	access := path + "/" + member.ID
	call(created.Token, http.MethodPatch, access, `{"role":"admin"}`, http.StatusForbidden, nil)
	call(admin, http.MethodPatch, access, `{"role":"admin"}`, http.StatusNoContent, nil)
	call(created.Token, http.MethodGet, path, "", http.StatusUnauthorized, nil)
	call(admin, http.MethodPatch, access, `{"disabled":true}`, http.StatusNoContent, nil)
	call("", http.MethodPost, "/api/recover", recovery, http.StatusForbidden, nil)
	call(created.Token, http.MethodGet, "/api/bots", "", http.StatusUnauthorized, nil)
	call(admin, http.MethodPatch, access, `{"role":"user"}`, http.StatusNoContent, nil)
	call(created.Token, http.MethodGet, "/api/bots", "", http.StatusUnauthorized, nil)
	call(admin, http.MethodPatch, access, `{"disabled":false}`, http.StatusNoContent, nil)
	call(created.Token, http.MethodGet, "/api/bots", "", http.StatusUnauthorized, nil)
	var replacement struct {
		Token string `json:"token"`
	}
	call("", http.MethodPost, "/api/recover", recovery, http.StatusOK, &replacement)
	call("", http.MethodPost, "/api/recover", recovery, http.StatusForbidden, nil)
	call(replacement.Token, http.MethodGet, "/api/bots", "", http.StatusOK, nil)
	call(replacement.Token, http.MethodGet, path, "", http.StatusForbidden, nil)
	// An administrator with no claimed credential or recovery code cannot
	// take over as the only administrator.
	call(admin, http.MethodPost, path, `{"name":"Pending admin","role":"admin"}`, http.StatusCreated, nil)
	call(admin, http.MethodPatch, path+"/owner", `{"role":"user"}`, http.StatusForbidden, nil)
	call(admin, http.MethodPatch, path+"/owner", `{"disabled":true}`, http.StatusForbidden, nil)
	call(admin, http.MethodPatch, path+"/owner", `{"role":"admin"}`, http.StatusNoContent, nil)
	call(admin, http.MethodGet, path, "", http.StatusOK, nil)
	call("", http.MethodGet, "/install-machine.sh", "", http.StatusOK, nil)
	for _, blocked := range []string{"/api/settings/preview", "/api/automations", "/api/../api/bots", "/hooks/events/a"} {
		call(admin, http.MethodGet, blocked, "", http.StatusForbidden, nil)
	}
}

func TestUserSigningOutOnlyRevokesCurrentDevice(t *testing.T) {
	t.Parallel()
	ctx, dir := t.Context(), t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	token, err := sqlc.New(conn).GetAccessToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	srv := httptest.NewServer(server.New(server.Config{AccountDB: conn}))
	defer srv.Close()
	call := func(client *http.Client, method, path, body string, want int) []*http.Cookie {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, res.StatusCode, want)
		}
		return res.Cookies()
	}
	device := func() (*http.Client, string) {
		t.Helper()
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Jar: jar, Transport: srv.Client().Transport}
		cookies := call(client, http.MethodPost, "/api/session", fmt.Sprintf(`{"token":%q}`, token), http.StatusNoContent)
		if len(cookies) != 1 || cookies[0].Value == "" {
			t.Fatal("sign-in did not issue a device cookie")
		}
		return client, cookies[0].Value
	}
	first, credential := device()
	second, _ := device()
	const users = "/api/settings/users"
	call(first, http.MethodGet, users, "", http.StatusOK)
	call(second, http.MethodGet, users, "", http.StatusOK)
	call(srv.Client(), http.MethodPost, "/api/session", fmt.Sprintf(`{"token":%q}`, credential), http.StatusUnauthorized)
	call(first, http.MethodDelete, "/api/session", "", http.StatusNoContent)
	call(first, http.MethodGet, users, "", http.StatusUnauthorized)
	call(second, http.MethodGet, users, "", http.StatusOK)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+users, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed signed-out credential: %d", res.StatusCode)
	}
}

// The isolated tests discard the enrollment code unless they test recovery.
