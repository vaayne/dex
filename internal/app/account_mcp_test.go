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
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/mcptest"
)

func TestUserManagesAccountMCP(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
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
	users := []string{"owner"}
	tokens := []string{owner}
	for _, name := range []string{"Member One", "Member Two"} {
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
		users, tokens = append(users, user.ID), append(tokens, token)
	}
	const bot = "fixture-shared"
	if _, err := conn.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at,shareable)
		VALUES (?, 'Shared Bot', '', '', 'owner', 1, 1)`, bot); err != nil {
		t.Fatal(err)
	}
	if err := q.EnsureWorkspace(ctx, sqlc.EnsureWorkspaceParams{UserID: "owner", BotID: bot, RuntimeID: "fixture-owner-runtime"}); err != nil {
		t.Fatal(err)
	}
	for _, user := range users[1:] {
		if err := (account.Grant{Actor: "owner", User: user, Kind: "bot", ID: bot}).Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}
	labels := []string{"owner-mcp", "first-mcp", "second-mcp"}
	var calls [3]atomic.Int32
	blocked, release := make(chan struct{}), make(chan struct{})
	var shouldBlock atomic.Bool
	mux := http.NewServeMux()
	for i, label := range labels {
		notes := &mcptest.Server{Dir: t.TempDir()}
		writeFile(t, filepath.Join(notes.Dir, "notes.txt"), label)
		mux.HandleFunc("/"+label, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer auth-"+label {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			calls[i].Add(1)
			if i == 1 && shouldBlock.Load() {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(raw))
				if bytes.Contains(raw, []byte(`"method":"tools/call"`)) && shouldBlock.CompareAndSwap(true, false) {
					close(blocked)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			if i != 2 {
				notes.ServeHTTP(w, r)
				return
			}
			// A Streamable HTTP MCP response may carry the JSON-RPC result as SSE.
			response := httptest.NewRecorder()
			notes.ServeHTTP(response, r)
			if response.Code != http.StatusOK {
				w.WriteHeader(response.Code)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", bytes.TrimSpace(response.Body.Bytes()))
		})
	}
	remote := httptest.NewServer(mux)
	defer remote.Close()
	oauth := startMcpOAuthFixture(t)
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		label := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer model-")
		var input struct {
			Messages []struct {
				Role    string         `json:"role"`
				Content jsontext.Value `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.UnmarshalRead(r.Body, &input); err != nil || len(input.Messages) == 0 || !slices.Contains(labels, label) {
			t.Error("unexpected model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msg := input.Messages[len(input.Messages)-1]
		if msg.Role == "tool" && !bytes.Contains(msg.Content, []byte("mcp__duplicate__read")) {
			if !bytes.Contains(msg.Content, []byte(label)) {
				t.Error("MCP tool did not read the initiating account's fixture")
			}
			for _, other := range labels {
				if other != label && bytes.Contains(msg.Content, []byte(other)) {
					t.Error("MCP tool read a different account's fixture")
				}
			}
			sseAssistantText(w, "MCP checked.")
			return
		}
		offered := false
		for _, tool := range input.Tools {
			offered = offered || tool.Function.Name == "mcp__duplicate__read"
		}
		if !offered {
			sseToolCall(w, label+"-search", "tool_search", `{"query":"mcp__duplicate__read"}`)
			return
		}
		suffix := "-read"
		for _, m := range slices.Backward(input.Messages) {
			if m.Role == "user" {
				if bytes.Contains(m.Content, []byte("Read during revoke")) {
					suffix = "-inflight"
				}
				break
			}
		}
		sseToolCall(w, label+suffix, "mcp__duplicate__read", "{}")
	}))
	defer model.Close()
	for i, user := range users {
		label := labels[i]
		if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id,name,api,models,base_url,api_key,owner_id,created_at)
			VALUES (?,?,'openai-completions','test',?,?,?,1)`, label, label, model.URL, "model-"+label, user); err != nil {
			t.Fatal(err)
		}
	}
	instance, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(),
		AccountProviderTransport: model.Client().Transport, AccountMCPTransport: remote.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	srv := httptest.NewServer(instance.Handler())
	defer srv.Close()
	browserSessions := map[string]*http.Cookie{}
	call := func(token, method, path string, input any, want int, cookies ...*http.Cookie) ([]*http.Cookie, string) {
		t.Helper()
		var body []byte
		if input != nil {
			var err error
			body, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			if strings.HasPrefix(req.URL.Path, "/mcp/oauth/") {
				cookie := browserSessions[token]
				if cookie == nil {
					t.Fatal("account has no browser session")
				}
				req.AddCookie(cookie)
			} else {
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d", method, req.URL.Path, res.StatusCode, want)
		}
		return res.Cookies(), string(got)
	}
	for _, token := range tokens {
		cookies, _ := call("", "POST", "/api/session", map[string]string{"token": token}, 204)
		if len(cookies) != 1 || cookies[0].Name != "dex_session" ||
			cookies[0].SameSite != http.SameSiteStrictMode || !cookies[0].HttpOnly {
			t.Fatal("account browser session cookie must stay on the Dex site")
		}
		browserSessions[token] = cookies[0]
	}
	const shared = "/api/integrations/mcp"
	const botAPI = "/api/bots/" + bot
	const botMCP = botAPI + "/integrations/mcp"
	const vaultAPI = botAPI + "/vault"
	scopes := []struct{ path, sharedName, privatePrefix string }{
		{shared, "personal", "personal-"},
		{botMCP, "duplicate", "bot-"},
	}
	for i, token := range tokens {
		label := labels[i]
		target := remote.URL + "/" + label
		call(token, "PUT", vaultAPI, map[string]string{"scope": "agent", "name": "MCP", "value": "Bearer auth-" + label}, 200)
		call(token, "POST", botMCP, map[string]any{"name": "duplicate", "url": target, "headers": map[string]string{"Authorization": "vault:MCP"}}, 201)
		call(token, "POST", shared, map[string]string{"name": "personal", "url": target}, 201)
		for _, scope := range scopes {
			conf := scope.path + "/" + scope.sharedName
			privateName := scope.privatePrefix + label
			call(token, "POST", scope.path, map[string]string{"name": privateName, "url": target}, 201)
			_, got := call(token, "GET", conf, nil, 200)
			if !strings.Contains(got, target) || strings.Contains(got, "Bearer auth-"+label) {
				t.Fatal("MCP detail did not return only account configuration")
			}
			call(token, "PUT", conf+"/enabled", map[string]bool{"enabled": false}, 200)
			call(token, "PUT", conf+"/enabled", map[string]bool{"enabled": true}, 200)
			if i > 0 {
				call(token, "PUT", scope.path+"/"+privateName, map[string]string{"type": "stdio", "command": "ignored"}, 400)
				call(token, "POST", scope.path, map[string]string{"name": "stdio", "type": "stdio", "command": "ignored"}, 400)
			}
		}
	}
	for i, token := range tokens {
		for j, label := range labels {
			if i == j {
				continue
			}
			for _, scope := range scopes {
				conf := scope.path + "/" + scope.privatePrefix + label
				call(token, "GET", conf, nil, 404)
				call(token, "PUT", conf, map[string]string{"url": remote.URL + "/" + label}, 404)
				call(token, "DELETE", conf, nil, 404)
				call(token, "PUT", conf+"/enabled", map[string]bool{"enabled": true}, 404)
			}
		}
	}
	for i, token := range tokens {
		for _, scope := range scopes {
			call(token, "DELETE", scope.path+"/"+scope.privatePrefix+labels[i], nil, 200)
		}
		call(token, "PUT", shared+"/personal", map[string]string{"url": remote.URL + "/" + labels[i], "type": "http"}, 200)
		call(token, "PUT", botMCP+"/duplicate", map[string]any{"url": remote.URL + "/" + labels[i], "type": "http", "headers": map[string]string{"Authorization": "vault:MCP"}}, 200)
	}

	// Each account connects the actual tool in its own shared-Bot runtime.
	var firstSession string
	for i, token := range tokens {
		label := labels[i]
		var main api.Session
		_, body := call(token, "GET", botAPI+"/sessions/main", nil, 200)
		if err := json.Unmarshal([]byte(body), &main); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("%s/sessions/%d", botAPI, main.Id)
		if i == 1 {
			firstSession = path
		}
		call(token, "PUT", path+"/settings", map[string]string{"provider": label, "modelId": "test"}, 200)
		call(token, "POST", botAPI+"/integrations/reload", nil, 200)
		watch := watchSessionPath(t, srv, path+"/events", token)
		defer watch.cancel()
		call(token, "POST", path+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Read MCP notes"}, 202)
		watch.until(t, "account MCP read to settle", func(tr *transcript) bool {
			return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
				return it.Kind == "tool" && it.ID == label+"-read" && it.Status == "done" && it.EntryID > 0
			})
		})
		watch.cancel()
		if calls[i].Load() == 0 {
			t.Fatal("local MCP fixture was not contacted")
		}
	}
	// The OAuth fixture exchanges only requests with the reference from this workspace.
	member := tokens[1]
	call(member, "PUT", vaultAPI, map[string]string{"scope": "agent", "name": "OAUTH", "value": "private-client-secret"}, 200)
	oauthURL := oauth.origin + "/mcp"
	call(member, "POST", botMCP, map[string]any{"name": "oauth-fixture", "url": oauthURL, "oauth": map[string]string{"clientId": "notes-client", "clientSecret": "vault:OAUTH"}}, 201)
	// Personal initiation uses the same OAuth discovery but never reads a Bot Vault.
	call(member, "POST", shared, map[string]any{"name": "oauth-personal", "url": oauthURL, "oauth": map[string]string{"clientId": "notes-client"}}, 201)
	type startResponse struct {
		URL       string `json:"authorizationUrl"`
		NativeURL string `json:"nativeStartUrl"`
	}
	start := func(path string, native bool) ([]*http.Cookie, startResponse) {
		t.Helper()
		res, body := call(member, "POST", path+"/oauth", map[string]any{"scope": "agent", "native": native}, 200)
		var out startResponse
		if err := json.Unmarshal([]byte(body), &out); err != nil || out.URL == "" {
			t.Fatal("missing account OAuth redirect")
		}
		return res, out
	}
	callback := func(start startResponse) string {
		t.Helper()
		auth, err := url.Parse(start.URL)
		if err != nil {
			t.Fatal(err)
		}
		oauth.challenge.Store(auth.Query().Get("code_challenge"))
		return "/mcp/oauth/callback?" + url.Values{"state": {auth.Query().Get("state")}, "code": {"good"}, "iss": {oauth.origin + "/tenant"}}.Encode()
	}
	personal, _ := start(shared+"/oauth-personal", false)
	if len(personal) != 1 {
		t.Fatal("missing browser binding")
	}
	_, native := start(botMCP+"/oauth-fixture", true)
	nativeURL, err := url.Parse(native.NativeURL)
	if err != nil || nativeURL.Path != "/mcp/oauth/start" {
		t.Fatal("missing account native start ticket")
	}
	call("", "GET", nativeURL.RequestURI(), nil, 401)
	call(tokens[2], "GET", nativeURL.RequestURI(), nil, 400)
	begin, _ := call(member, "GET", nativeURL.RequestURI(), nil, 302)
	if len(begin) != 1 {
		t.Fatal("missing native browser binding")
	}
	end := callback(native)
	call("", "GET", end, nil, 401)
	call(tokens[0], "GET", end, nil, 400, begin...)
	call(tokens[2], "GET", end, nil, 400, begin...)
	if oauth.exchanges.Load() != 0 {
		t.Fatal("unauthorized callback exchanged a code")
	}
	call("", "GET", end, nil, 303, begin...)
	call(member, "GET", end, nil, 400, begin...)
	if oauth.exchanges.Load() != 1 {
		t.Fatal("account OAuth completion did not exchange once")
	}
	_, detail := call(member, "GET", botMCP+"/oauth-fixture", nil, 200)
	if !strings.Contains(detail, "authorized") || strings.Contains(detail, "old-access-token") || strings.Contains(detail, "private-client-secret") {
		t.Fatal("OAuth detail omitted authorization or exposed a credential")
	}
	for _, other := range []string{tokens[0], tokens[2]} {
		call(other, "GET", botMCP+"/oauth-fixture", nil, 404)
		call(other, "GET", shared+"/oauth-personal", nil, 404)
	}
	pending, out := start(botMCP+"/oauth-fixture", false)
	oldCallback := callback(out)
	_, oldNative := start(botMCP+"/oauth-fixture", true)
	oldTicket, err := url.Parse(oldNative.NativeURL)
	if err != nil {
		t.Fatal(err)
	}
	grant := account.Grant{Actor: "owner", User: users[1], Kind: "bot", ID: bot}
	watch := watchSessionPath(t, srv, firstSession+"/events", member)
	defer watch.cancel()
	shouldBlock.Store(true)
	call(member, "POST", firstSession+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Read during revoke"}, 202)
	select {
	case <-blocked:
	case <-time.After(15 * time.Second):
		t.Fatal("local MCP tool did not reach the revoke synchronization point")
	}
	if err := grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	call(member, "POST", botMCP, map[string]string{"name": "fresh", "url": remote.URL + "/fixture"}, 404)
	call(member, "PUT", botMCP+"/duplicate", map[string]string{"url": remote.URL + "/fixture"}, 404)
	call(member, "PUT", botMCP+"/duplicate/enabled", map[string]bool{"enabled": true}, 404)
	call(member, "POST", botMCP+"/oauth-fixture/oauth", map[string]string{"scope": "agent"}, 404)
	call(member, "POST", botAPI+"/integrations/reload", nil, 404)
	call(member, "GET", shared+"/personal", nil, 200)
	if err := grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	close(release)
	watch.cancel()
	watch = watchSessionPath(t, srv, firstSession+"/events", member)
	defer watch.cancel()
	watch.until(t, "revoked MCP tool to stop", func(tr *transcript) bool {
		return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "tool" && it.ID == labels[1]+"-inflight" && it.Status == "error" &&
				!strings.Contains(it.Output, labels[1])
		})
	})
	watch.cancel()
	call(member, "GET", oldTicket.RequestURI(), nil, 400)
	call(member, "GET", oldCallback, nil, 400, pending...)
	if oauth.exchanges.Load() != 1 {
		t.Fatal("regrant revived old OAuth authorization")
	}
	call(member, "DELETE", botMCP+"/duplicate", nil, 200)
	call(tokens[2], "GET", botMCP+"/duplicate", nil, 200)
	// All thirteen OpenAPI host-plugin operations stay admin-only (members receive 403).
	for _, route := range []string{
		"GET /api/settings/plugins", "POST /api/settings/plugins",
		"GET /api/settings/plugins/source/file", "PUT /api/settings/plugins/source/file", "DELETE /api/settings/plugins/source/file",
		"GET /api/settings/plugins/sample/logs", "DELETE /api/settings/plugins/sample",
		"PUT /api/settings/plugins/sample/enabled", "PUT /api/settings/plugins/sample/tools/scope",
		"PUT /api/settings/plugins/sample/tools/config", "PUT /api/settings/plugins/sample/tools/secrets/sample",
		"GET " + botAPI + "/integrations/plugin-tools", "PUT " + botAPI + "/integrations/plugin-tools",
	} {
		method, path, _ := strings.Cut(route, " ")
		for _, token := range tokens[1:] {
			call(token, method, path, nil, 403)
		}
	}
}
