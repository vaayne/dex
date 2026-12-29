package app_test

import (
	"bytes"
	"context"
	"database/sql"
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
	"github.com/vaayne/dex/internal/engine"
)

func TestUserManagesPrivatePromptThroughAccountChat(t *testing.T) {
	t.Parallel()
	// Given an owner and a member who share a Bot and a Provider.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	ownerToken, err := installationTokenForTest(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	code, err := account.Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := account.Claim(ctx, conn, code)
	if err != nil {
		t.Fatal(err)
	}
	member, err := account.Authenticate(ctx, sqlc.New(conn), memberToken)
	if err != nil {
		t.Fatal(err)
	}

	type creation struct {
		name       string
		registered chan bool
		release    <-chan struct{}
	}
	creations := make(chan creation, 1)
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(body, &input); err != nil || len(input.Messages) == 0 {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		registered := false
		for _, tool := range input.Tools {
			registered = registered || tool.Function.Name == "prompt_create"
		}
		last := input.Messages[len(input.Messages)-1]
		if last.Role == "user" && !registered {
			sseToolCall(w, "search-prompt", "tool_search", `{"query":"prompt_create"}`)
			return
		}
		if last.Role == "tool" && !strings.Contains(last.Content, "Deferred matches") {
			_, _ = fmt.Fprint(w, `data: {"id":"prompt-run","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":"Tool complete"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		var call creation
		select {
		case call = <-creations:
		default:
			t.Error("unexpected model request without a queued Prompt tool call")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call.registered <- registered
		if !registered {
			return
		}
		if call.release != nil {
			select {
			case <-call.release:
			case <-r.Context().Done():
				return
			}
		}
		args, err := json.Marshal(api.PromptInput{Name: call.name, Body: "member-private"})
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintf(w, `data: {"id":"prompt-run","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"prompt_create","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", call.name, args)
	}))
	t.Cleanup(model.Close)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable)
		    VALUES ('coder','Coder','fixture','test','owner',1,1);
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable)
		    VALUES ('fixture','Fixture','openai-completions','test',?,'fixture',1,1);
	`, model.URL); err != nil {
		t.Fatal(err)
	}
	for kind, id := range map[string]string{"bot": "coder", "provider": "fixture"} {
		if err := (account.Grant{Actor: "owner", User: member.ID, Kind: kind, ID: id}).Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}

	instance, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(), AccountProviderTransport: model.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = instance.Close() })
	srv := httptest.NewServer(instance.Handler())
	t.Cleanup(srv.Close)
	request := func(token, method, path string, input any, want int, output any) {
		t.Helper()
		var encoded []byte
		if input != nil {
			var err error
			encoded, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(encoded))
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
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, want, body)
		}
		if output != nil {
			if err := json.Unmarshal(body, output); err != nil {
				t.Fatal(err)
			}
		}
	}

	var ownerPrompt api.Prompt
	request(ownerToken, http.MethodPost, "/api/settings/prompts", api.PromptInput{Name: "same", Body: "owner-private"}, http.StatusCreated, &ownerPrompt)
	var main api.Session
	const bot = "/api/bots/coder"
	request(memberToken, http.MethodGet, bot+"/sessions/main", nil, http.StatusOK, &main)
	sessionPath := fmt.Sprintf("%s/sessions/%d", bot, main.Id)
	request(memberToken, http.MethodPut, sessionPath+"/settings", map[string]string{"provider": "fixture", "modelId": "test"}, http.StatusOK, nil)
	watch := watchSessionPath(t, srv, sessionPath+"/events", memberToken)
	defer watch.cancel()

	send := func(name string, release <-chan struct{}) {
		t.Helper()
		registered := make(chan bool, 1)
		creations <- creation{name: name, registered: registered, release: release}
		request(memberToken, http.MethodPost, sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Save this Prompt"}, http.StatusAccepted, nil)
		select {
		case offered := <-registered:
			if !offered {
				t.Fatal("account chat did not register prompt_create")
			}
		case <-ctx.Done():
			t.Fatal("account chat did not contact the model")
		}
	}
	historyTool := func(id string) engine.Item {
		t.Helper()
		var history engine.History
		request(memberToken, http.MethodGet, sessionPath+"/history?before=9000000000000", nil, http.StatusOK, &history)
		for _, item := range history.Items {
			if item.Kind == "tool" && item.ID == id && item.EntryID > 0 {
				return item
			}
		}
		return engine.Item{}
	}
	// When the member saves a Prompt through account chat.
	send("same", nil)
	watch.until(t, "first Prompt turn to settle", func(tr *transcript) bool {
		return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "tool" && it.ID == "same" && it.Status == "done" && it.EntryID > 0
		})
	})
	// Then each account has its own Prompt with the same name.
	var memberPrompts api.PromptList
	eventually(t, "member's Prompt is visible through HTTP", func() (bool, any) {
		request(memberToken, http.MethodGet, "/api/settings/prompts", nil, http.StatusOK, &memberPrompts)
		return len(memberPrompts.Prompts) != 0, memberPrompts
	})
	if len(memberPrompts.Prompts) != 1 || memberPrompts.Prompts[0].Name != "same" || memberPrompts.Prompts[0].Id == ownerPrompt.Id {
		t.Fatalf("member's Prompt library: %+v", memberPrompts)
	}
	var memberPrompt api.Prompt
	request(memberToken, http.MethodGet, "/api/settings/prompts/"+memberPrompts.Prompts[0].Id, nil, http.StatusOK, &memberPrompt)
	if memberPrompt.Body != "member-private" {
		t.Fatalf("member's Prompt: %+v", memberPrompt)
	}
	request(ownerToken, http.MethodGet, "/api/settings/prompts/"+memberPrompt.Id, nil, http.StatusNotFound, nil)
	request(memberToken, http.MethodGet, "/api/settings/prompts/"+ownerPrompt.Id, nil, http.StatusNotFound, nil)
	// A replacement grant rejects an old call and allows a new call.
	for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "fixture"}} {
		name := "obsolete-" + resource.kind
		release := make(chan struct{})
		send(name, release)
		func() {
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			q := sqlc.New(tx)
			// Hold the writer so the model finishes before the Prompt operation can write.
			if err := q.LockOperations(ctx); err != nil {
				t.Fatal(err)
			}
			close(release)
			watch.until(t, resource.kind+" Prompt tool to reach the write barrier", func(tr *transcript) bool {
				return slices.ContainsFunc(tr.items, func(it item) bool {
					return it.Kind == "tool" && it.ID == name && it.Status == "running" && it.EntryID > 0
				})
			})
			now := time.Now().UnixMilli()
			count, err := q.RevokeResource(ctx, sqlc.RevokeResourceParams{ActorID: "owner", UserID: member.ID, Kind: resource.kind, ResourceID: resource.id, Now: sql.NullInt64{Int64: now, Valid: true}})
			if err != nil || count != 1 {
				t.Fatalf("revoke %s: %d rows, %v", resource.kind, count, err)
			}
			count, err = q.GrantResource(ctx, sqlc.GrantResourceParams{ActorID: "owner", UserID: member.ID, Kind: resource.kind, ResourceID: resource.id, Now: now})
			if err != nil || count != 1 {
				t.Fatalf("grant %s: %d rows, %v", resource.kind, count, err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}()
		eventually(t, "obsolete Prompt tool settles after "+resource.kind+" replacement", func() (bool, any) {
			result := historyTool(name)
			return result.Output != "", result
		})
		if result := historyTool(name); result.Status != "error" || !strings.Contains(result.Output, account.ErrDenied.Error()) {
			t.Fatalf("obsolete %s tool: %+v", resource.kind, result)
		}
		request(memberToken, http.MethodGet, "/api/settings/prompts", nil, http.StatusOK, &memberPrompts)
		if slices.ContainsFunc(memberPrompts.Prompts, func(p api.PromptSummary) bool { return p.Name == name }) {
			t.Fatalf("obsolete %s tool wrote a Prompt", resource.kind)
		}
	}
	send("fresh", nil)
	eventually(t, "new Prompt tool can use the current grants", func() (bool, any) {
		status := historyTool("fresh").Status
		return status == "done", status
	})
	request(memberToken, http.MethodGet, "/api/settings/prompts", nil, http.StatusOK, &memberPrompts)
	fresh := slices.IndexFunc(memberPrompts.Prompts, func(p api.PromptSummary) bool { return p.Name == "fresh" })
	hasOriginal := slices.ContainsFunc(memberPrompts.Prompts, func(p api.PromptSummary) bool {
		return p.Id == memberPrompt.Id && p.Name == memberPrompt.Name
	})
	if len(memberPrompts.Prompts) != 2 || fresh < 0 || !hasOriginal {
		t.Fatalf("expected the member's original and new Prompts: %+v", memberPrompts)
	}
	freshPath := "/api/settings/prompts/" + memberPrompts.Prompts[fresh].Id
	var freshPrompt api.Prompt
	request(memberToken, http.MethodGet, freshPath, nil, http.StatusOK, &freshPrompt)
	if freshPrompt.Name != "fresh" || freshPrompt.Body != "member-private" {
		t.Fatalf("new tool saved an unexpected Prompt: %+v", freshPrompt)
	}
	request(ownerToken, http.MethodGet, freshPath, nil, http.StatusNotFound, nil)
	var ownerPrompts api.PromptList
	request(ownerToken, http.MethodGet, "/api/settings/prompts", nil, http.StatusOK, &ownerPrompts)
	if len(ownerPrompts.Prompts) != 1 || ownerPrompts.Prompts[0].Id != ownerPrompt.Id {
		t.Fatalf("expected only the owner's original Prompt: %+v", ownerPrompts)
	}
	var original api.Prompt
	request(ownerToken, http.MethodGet, "/api/settings/prompts/"+ownerPrompt.Id, nil, http.StatusOK, &original)
	if original != ownerPrompt {
		t.Fatalf("owner's Prompt changed: %+v", original)
	}
}
