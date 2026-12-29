package app_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserManagesAccountIntegrations(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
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
	create := func(name string) (string, sqlc.AuthenticateUserRow) {
		t.Helper()
		code, err := account.Create(ctx, conn, "owner", name, "user")
		if err != nil {
			t.Fatal(err)
		}
		token, err := account.Claim(ctx, conn, code)
		if err != nil {
			t.Fatal(err)
		}
		row, err := account.Authenticate(ctx, q, token)
		if err != nil {
			t.Fatal(err)
		}
		return token, row
	}
	first, firstUser := create("Member One")
	second, secondUser := create("Member Two")
	const botID = "fixture-shared"
	if _, err := conn.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at,shareable)
		VALUES (?, 'Shared Bot', '', '', 'owner', 1, 1)`, botID); err != nil {
		t.Fatal(err)
	}
	if err := q.EnsureWorkspace(ctx, sqlc.EnsureWorkspaceParams{UserID: "owner", BotID: botID, RuntimeID: "fixture-owner-runtime"}); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{firstUser.ID, secondUser.ID} {
		if err := (account.Grant{Actor: "owner", User: user, Kind: "bot", ID: botID}).Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("catalog received private authorization")
		}
		var payload string
		switch r.URL.Path {
		case "/api/skills/search":
			payload = `{"skills":[],"total":0,"limit":20}`
		case "/v0/servers":
			payload = `{"servers":[]}`
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := io.WriteString(w, payload); err != nil {
			t.Error("could not write catalog fixture")
		}
	}))
	defer upstream.Close()
	labels := []string{"owner-only", "first-only", "second-only"}
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		label := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer integration-")
		var input struct {
			Messages []struct {
				Role    string         `json:"role"`
				Content jsontext.Value `json:"content"`
			} `json:"messages"`
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || !slices.Contains(labels, label) || json.Unmarshal(raw, &input) != nil || len(input.Messages) == 0 {
			t.Error("integration run did not use the initiating account's model")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msg := input.Messages[len(input.Messages)-1]
		if msg.Role == "tool" {
			if bytes.Contains(msg.Content, []byte("Deferred matches")) {
				sseToolCall(w, label+"-secret_list", "secret_list", "{}")
				return
			}
			expected := label
			if bytes.Contains(msg.Content, []byte("DUPLICATE")) {
				expected = strings.ToUpper(strings.ReplaceAll(label, "-", "_"))
			}
			if !bytes.Contains(msg.Content, []byte(expected)) || bytes.Contains(msg.Content, []byte("synthetic-vault-value-")) {
				t.Error("runtime tool did not return only account metadata or Skill content")
			}
			for _, other := range labels {
				if other != label && (bytes.Contains(msg.Content, []byte(other)) || bytes.Contains(msg.Content, []byte(strings.ToUpper(strings.ReplaceAll(other, "-", "_"))))) {
					t.Error("runtime tool returned another user's content")
				}
			}
			sseAssistantText(w, "Integration checked.")
			return
		}
		tool := "skill_read"
		args := `{"path":"agent/duplicate/SKILL.md"}`
		if bytes.Contains(msg.Content, []byte("List my Vault")) {
			tool, args = "tool_search", `{"query":"secret_list"}`
		}
		sseToolCall(w, label+"-"+tool, tool, args)
	}))
	defer model.Close()
	for i, user := range []string{"owner", firstUser.ID, secondUser.ID} {
		label := labels[i]
		if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id,name,api,models,base_url,api_key,owner_id,created_at)
			VALUES (?,?,'openai-completions','test',?,?,?,1)`, label, label, model.URL, "integration-"+label, user); err != nil {
			t.Fatal(err)
		}
	}
	instance, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(), SkillCatalogURL: upstream.URL, McpRegistryURL: upstream.URL, AccountProviderTransport: model.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	srv := httptest.NewServer(instance.Handler())
	defer srv.Close()
	call := func(token, method, path string, input any, want int) string {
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
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d", method, path, res.StatusCode, want)
		}
		return string(body)
	}
	const integrations = "/api/integrations"
	call(first, "GET", integrations, nil, 200)
	call(first, "GET", integrations+"/catalog/skills", nil, 200)
	call(first, "GET", integrations+"/catalog/mcp", nil, 200)
	const botPath = "/api/bots/" + botID
	const botIntegrations = botPath + "/integrations"
	const vaultPath = botPath + "/vault"
	for i, token := range []string{owner, first, second} {
		label := labels[i]
		content := "---\nname: duplicate\ndescription: " + label + "\n---\n" + label
		for _, path := range []string{integrations, botIntegrations} {
			call(token, "POST", path+"/skills", map[string]string{"name": "duplicate", "content": content}, 201)
			if got := call(token, "GET", path+"/skills/duplicate", nil, 200); !strings.Contains(got, label) {
				t.Fatal("account skill content missing")
			}
			call(token, "PUT", path+"/skills/duplicate", map[string]string{"content": content + " updated"}, 200)
			call(token, "POST", path+"/skills", map[string]string{"name": label, "content": "---\nname: " + label + "\ndescription: private\n---\nprivate"}, 201)
		}
		value := "synthetic-vault-value-" + label
		for _, name := range []string{"DUPLICATE", strings.ToUpper(strings.ReplaceAll(label, "-", "_"))} {
			got := call(token, "PUT", vaultPath, map[string]string{"scope": "agent", "name": name, "value": value}, 200)
			if strings.Contains(got, value) {
				t.Fatal("secret value in Vault write response")
			}
		}
	}
	for i, token := range []string{owner, first, second} {
		for j, label := range []string{"owner-only", "first-only", "second-only"} {
			if i == j {
				continue
			}
			for _, path := range []string{integrations, botIntegrations} {
				if strings.Contains(call(token, "GET", path, nil, 200), label) {
					t.Fatal("foreign skill listed")
				}
				call(token, "GET", path+"/skills/"+label, nil, 404)
				call(token, "PUT", path+"/skills/"+label, map[string]string{"content": "ignored"}, 404)
				call(token, "DELETE", path+"/skills/"+label, nil, 404)
			}
			if strings.Contains(call(token, "GET", vaultPath, nil, 200), strings.ToUpper(strings.ReplaceAll(label, "-", "_"))) {
				t.Fatal("foreign Vault metadata listed")
			}
		}
	}
	for i, token := range []string{owner, first, second} {
		label := labels[i]
		var main api.Session
		if err := json.Unmarshal([]byte(call(token, "GET", botPath+"/sessions/main", nil, 200)), &main); err != nil {
			t.Fatal(err)
		}
		sessionPath := fmt.Sprintf("%s/sessions/%d", botPath, main.Id)
		call(token, "PUT", sessionPath+"/settings", map[string]string{"provider": label, "modelId": "test"}, 200)
		call(token, "POST", botIntegrations+"/reload", nil, 200)
		watch := watchSessionPath(t, srv, sessionPath+"/events", token)
		defer watch.cancel()
		for _, test := range []struct{ tool, text string }{{"skill_read", "Read my Bot Skill"}, {"secret_list", "List my Vault"}} {
			call(token, "POST", sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: test.text}, 202)
			watch.until(t, "account integration tool to settle", func(tr *transcript) bool {
				return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
					return it.Kind == "tool" && it.ID == label+"-"+test.tool && it.Status == "done" && it.EntryID > 0
				})
			})
		}
		watch.cancel()
	}
	call(second, "GET", "/api/bots/"+firstUser.DefaultBotID+"/integrations", nil, 404)
	foreignVault := "/api/bots/" + firstUser.DefaultBotID + "/vault"
	call(owner, "GET", foreignVault, nil, 404)
	call(second, "PUT", foreignVault, map[string]string{"scope": "agent", "name": "DUPLICATE", "value": "synthetic"}, 404)
	call(owner, "DELETE", foreignVault+"?scope=agent&name=DUPLICATE", nil, 404)
	call(first, "PUT", vaultPath, map[string]string{"scope": "dex", "name": "DUPLICATE", "value": "synthetic"}, 403)
	call(first, "GET", botIntegrations+"/mcp", nil, 404)
	call(first, "DELETE", vaultPath+"?scope=agent&name=DUPLICATE", nil, 200)
	if !strings.Contains(call(second, "GET", vaultPath, nil, 200), "DUPLICATE") {
		t.Fatal("member deleted another account's Vault entry")
	}
	call(first, "DELETE", botIntegrations+"/skills/duplicate", nil, 200)
	call(first, "DELETE", integrations+"/skills/duplicate", nil, 200)
	call(second, "GET", botIntegrations+"/skills/duplicate", nil, 200)
	g := account.Grant{Actor: "owner", User: firstUser.ID, Kind: "bot", ID: botID}
	if err := g.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		var body any
		path := vaultPath
		if method == "PUT" {
			body = map[string]string{"scope": "agent", "name": "DUPLICATE", "value": "synthetic"}
		}
		if method == "DELETE" {
			path += "?scope=agent&name=DUPLICATE"
		}
		call(first, method, path, body, 404)
	}
	call(first, "POST", botIntegrations+"/reload", nil, 404)
	call(first, "PUT", botIntegrations+"/skills/first-only", map[string]string{"content": "ignored"}, 404)
	call(second, "POST", botIntegrations+"/reload", nil, 200)
	call(owner, "GET", botIntegrations+"/skills/owner-only", nil, 200)
}
