package app_test

import (
	"bytes"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserManagesAccountPersonalSettings(t *testing.T) {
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
	claim := func(name string) string {
		t.Helper()
		code, err := account.Create(ctx, conn, "owner", name, "user")
		if err != nil {
			t.Fatal(err)
		}
		token, err := account.Claim(ctx, conn, code)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	member, other := claim("Member"), claim("Other")
	var modelsCalls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelsCalls.Add(1)
		if r.URL.Path != "/original/models" || r.Header.Get("Authorization") != "Bearer discovery-fixture" {
			t.Error("discovery used the wrong endpoint or credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, err := w.Write([]byte(`{"data":[{"id":"local-model"}]}`)); err != nil {
			t.Error("could not write fixture model response")
		}
	}))
	defer upstream.Close()
	a, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(), AccountProviderTransport: upstream.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	send := func(method, path, token, contentType string, body io.Reader, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", contentType)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d", method, path, res.StatusCode, want)
		}
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	call := func(method, path, token, body string, want int) string {
		t.Helper()
		return send(method, path, token, "application/json", strings.NewReader(body), want)
	}
	call("GET", "/api/settings/model-templates", member, "", 200)
	provider := "/api/settings/providers/member-provider"
	endpoint := upstream.URL + "/original"
	call("PUT", provider, member, `{"api":"openai-completions","baseUrl":"`+endpoint+`","apiKey":"discovery-fixture","models":["local-model"]}`, 200)
	call("PUT", provider, member, `{"api":"openai-completions","baseUrl":"`+upstream.URL+`/different","models":["local-model"]}`, 404)
	discover := func(base string) string {
		return `{"providerId":"member-provider","api":"openai-completions","baseUrl":"` + base + `"}`
	}
	q := sqlc.New(conn)
	memberRow, err := account.Authenticate(ctx, q, member)
	if err != nil {
		t.Fatal(err)
	}
	otherRow, err := account.Authenticate(ctx, q, other)
	if err != nil {
		t.Fatal(err)
	}
	const sharing = "/api/settings/sharing"
	const grants = "/api/settings/users/grants"
	share := func(kind, id string) {
		t.Helper()
		call("PUT", sharing, member, `{"kind":"`+kind+`","id":"`+id+`","shareable":true}`, 204)
	}
	grant := func(kind, id string, allow bool) {
		t.Helper()
		raw, err := json.Marshal(api.SetUserGrantJSONBody{Kind: api.SetUserGrantJSONBodyKind(kind), ResourceId: id, UserId: otherRow.ID, Allow: allow})
		if err != nil {
			t.Fatal(err)
		}
		call("PUT", grants, owner, string(raw), 204)
	}
	share("provider", "member-provider")
	grant("provider", "member-provider", true)
	const discovery = "/api/settings/provider-models"
	if body := call("POST", discovery, member, discover(endpoint), 200); !strings.Contains(body, "local-model") || strings.Contains(body, "discovery-fixture") {
		t.Fatal("wrong model discovery response")
	}
	call("POST", discovery, member, discover(upstream.URL+"/different"), 400)
	for _, foreign := range []string{owner, other} {
		call("POST", discovery, foreign, discover(endpoint), 404)
		call("GET", provider+"/quota", foreign, "", 404)
		call("DELETE", provider, foreign, "", 404)
	}
	// An enhanced legacy connection has transport-specific credentials. Account
	// model discovery must not reduce it to a plain endpoint and reuse its key.
	if _, err := conn.ExecContext(ctx, `
        INSERT INTO providers(id,name,api,base_url,models,created_at,owner_id,directory_id,connection,session_token,api_key)
        VALUES ('legacy-config','Legacy AWS','bedrock-converse-stream',?,'local-model',1,?,
                'amazon-bedrock','{"accessKeyId":"synthetic-private-access-id"}','synthetic-private-session','synthetic-private-key')
    `, endpoint, memberRow.ID); err != nil {
		t.Fatal(err)
	}
	legacy := "/api/settings/providers/legacy-config"
	call("PUT", legacy, member, `{"api":"openai-completions","baseUrl":"`+endpoint+`","models":["local-model"]}`, 404)
	for _, metadata := range []string{`"directoryId":"openai"`, `"connection":{"region":"us-east-1"}`, `"sessionToken":"synthetic-new-token"`} {
		call("PUT", provider, member, `{"api":"openai-completions","baseUrl":"`+endpoint+`","models":["local-model"],`+metadata+`}`, 400)
	}
	call("POST", discovery, member, `{"providerId":"legacy-config","api":"openai-completions","baseUrl":"`+endpoint+`"}`, 400)
	call("POST", discovery, member, `{"directoryId":"azure","providerId":"member-provider","api":"openai-completions","baseUrl":"`+endpoint+`"}`, 400)
	for _, token := range []string{owner, member, other} {
		if body := call("GET", "/api/settings", token, "", 200); strings.Contains(body, "synthetic-private-") {
			t.Fatal("Settings disclosed enhanced Provider credentials")
		}
	}

	if modelsCalls.Load() != 1 {
		t.Fatal("a denied discovery reached upstream")
	}
	if body := call("GET", provider+"/quota", member, "", 200); !strings.Contains(body, `"supported":false`) {
		t.Fatal("HTTP quota should report unsupported")
	}

	call("PUT", "/api/settings/context-window", member, `{"contextWindow":12345}`, 204)
	call("PUT", "/api/settings/quiet-hours", member, `{"start":"23:00","end":"07:00","timezone":"UTC"}`, 200)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO providers(id,name,api,args,owner_id,created_at) VALUES
		('member-group-a','Private OAR A','oar','fixture-runtime',?,1),
		('member-group-b','Private OAR B','oar','fixture-runtime',?,1);
	`, memberRow.ID, memberRow.ID); err != nil {
		t.Fatal(err)
	}
	group := `[{"runtime":"fixture-runtime","members":["member-group-a","member-group-b"],"threshold":75}]`
	call("PUT", "/api/settings/provider-groups", member, group, 204)
	call("PUT", "/api/settings/provider-groups", other, group, 404)
	for _, token := range []string{owner, other, member} {
		body := call("GET", "/api/settings", token, "", 200)
		private := strings.Contains(body, "12345") && strings.Contains(body, "23:00") && strings.Contains(body, "member-provider")
		if private != (token == member) || strings.Contains(body, "member-group-a") != (token == member) || strings.Contains(body, "discovery-fixture") {
			t.Fatal("wrong private settings projection")
		}
		if token == owner {
			call("GET", "/api/settings/onepassword", token, "", 200)
		} else {
			call("GET", "/api/settings/onepassword", token, "", 403)
			call("PUT", "/api/settings/onepassword", token, `{"mode":"local"}`, 403)
		}
	}

	botID := memberRow.DefaultBotID
	avatar := "/api/bots/" + botID + "/avatar-image"
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	part, err := writer.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatal(err)
	}
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10}
	if _, err := part.Write(png); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, foreign := range []string{owner, other} {
		send("PUT", avatar, foreign, writer.FormDataContentType(), bytes.NewReader(upload.Bytes()), 404)
		call("GET", avatar, foreign, "", 404)
	}
	send("PUT", avatar, member, writer.FormDataContentType(), bytes.NewReader(upload.Bytes()), 200)
	if body := call("GET", avatar, member, "", 200); body != string(png) {
		t.Fatal("wrong avatar image")
	}
	share("bot", botID)
	grant("bot", botID, true)
	if body := call("GET", avatar, other, "", 200); body != string(png) {
		t.Fatal("granted user could not read the avatar")
	}
	send("PUT", avatar, other, writer.FormDataContentType(), bytes.NewReader(upload.Bytes()), 404)
	grant("bot", botID, false)
	call("GET", avatar, other, "", 404)

	workspace, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: otherRow.ID, BotID: otherRow.DefaultBotID})
	if err != nil {
		t.Fatal(err)
	}
	access := sqlc.HTTPAccountParams{UserID: otherRow.ID, RuntimeID: workspace, ProviderID: "member-provider"}
	before, err := q.HTTPAccount(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	call("DELETE", provider, member, "", 200)
	call("GET", provider+"/quota", member, "", 404)
	call("PUT", provider, member, `{"api":"openai-completions","baseUrl":"`+endpoint+`","models":["local-model"]}`, 200)
	if _, err := q.HTTPAccount(ctx, access); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted grant survived recreating the provider")
	}
	share("provider", "member-provider")
	if _, err := q.HTTPAccount(ctx, access); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("sharing recreated provider revived its prior grant")
	}
	grant("provider", "member-provider", true)
	after, err := q.HTTPAccount(ctx, access)
	if err != nil || after.GrantVersion == before.GrantVersion || after.ApiKey != "" {
		t.Fatal("recreated provider retained its old grant or credential")
	}
	call("PATCH", "/api/settings/users/"+memberRow.ID, owner, `{"disabled":true}`, 204)
	call("GET", provider+"/quota", member, "", 401)
	call("DELETE", provider, member, "", 401)
	if _, err := q.HTTPAccount(ctx, access); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("suspending the provider owner left their provider in use")
	}
}
