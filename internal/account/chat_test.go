package account

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserSharesBotWithoutSharingConversation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	users := []string{"owner", "member", "member-two"}
	prompts := []string{"request owner", "request member", "request member-two"}
	markers := []string{"private-" + filepath.Base(root), "private-member-one", "private-member-two"}
	for i, user := range users {
		dir := root
		if user != "owner" {
			dir = filepath.Join(root, "users", user)
		}
		memory := filepath.Join(dir, "memory")
		if err := os.MkdirAll(memory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(memory, "MEMORY.md"), []byte(markers[i]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sample" {
			t.Error("wrong account")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		prompt := string(body)
		calls.Add(1)
		i := slices.IndexFunc(prompts, func(text string) bool { return strings.Contains(prompt, `"content":"`+text+`"`) })
		if i == -1 || !strings.Contains(prompt, "memory_read") {
			t.Error("missing the request or the private memory tool")
		} else {
			for j, marker := range markers {
				if strings.Contains(prompt, marker) != (i == j) {
					t.Error("incorrect private memory scope")
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"test-api\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"API reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	_, err = conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','member',1),('member-two','Member Two','user','member-two',1);
 INSERT INTO bots(id,name,model_provider,model_id,shareable,created_at) VALUES('coder','Coder','','',1,1);
 INSERT INTO providers(id,name,api,models,base_url,api_key,created_at,shareable) VALUES('sample','Sample','openai-completions','test-api',?,'sample',1,1)`, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range users[1:] {
		for kind, id := range map[string]string{"bot": "coder", "provider": "sample"} {
			grant := Grant{Actor: "owner", User: user, Kind: kind, ID: id}
			if err := grant.Set(ctx, conn, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	model := engine.ModelRef{Provider: "sample", ModelID: "test-api"}
	t.Run("concurrent inputs", func(t *testing.T) {
		for i, user := range users {
			t.Run(user, func(t *testing.T) {
				t.Parallel()
				chat, err := openChat(conn, root, user, srv.Client().Transport)
				if err != nil {
					t.Fatal(err)
				}
				defer chat.Close(t.Context())
				before, err := chat.History(t.Context(), "coder", math.MaxInt64, 100)
				if err != nil || len(before.Items) != 0 {
					t.Fatalf("private history: %v %d", err, len(before.Items))
				}
				submission, err := chat.Send(t.Context(), "coder", "same-request-id", prompts[i], model)
				if err != nil {
					t.Fatal(err)
				}
				wait, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				outcome, err := submission.Wait(wait)
				if err != nil || outcome.Answer != "API reply" {
					t.Fatalf("answer: %v %+v", err, outcome)
				}
			})
		}
	})
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err = db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	grant := Grant{Actor: "owner", User: "member", Kind: "bot", ID: "coder"}
	if err := grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	runtimes := make(map[string]bool)
	for i, user := range users {
		var runtime string
		err := conn.QueryRowContext(ctx, "SELECT runtime_id FROM bot_workspaces WHERE user_id = ? AND bot_id = 'coder'", user).Scan(&runtime)
		if err != nil || runtime == "" || runtimes[runtime] {
			t.Fatalf("private runtime for %s: %q, %v", user, runtime, err)
		}
		runtimes[runtime] = true
		dir := root
		if user != "owner" {
			dir = filepath.Join(root, "users", user)
		}
		store, err := sqlite.Open(ctx, filepath.Join(dir, "agents", runtime, "state.sqlite"), sqlite.Options{ReadOnly: true})
		if err != nil {
			t.Fatalf("read-only durable storage for %s: %v", user, err)
		}
		if err := store.Close(ctx); err != nil {
			t.Fatal(err)
		}
		chat, err := openChat(conn, root, user, srv.Client().Transport)
		if err != nil {
			t.Fatal(err)
		}
		defer chat.Close(ctx)
		history, err := chat.History(ctx, "coder", math.MaxInt64, 100)
		if err != nil {
			t.Fatal(err)
		}
		for j, text := range prompts {
			found := slices.ContainsFunc(history.Items, func(item engine.Item) bool { return item.Text == text })
			if found != (i == j) {
				t.Fatalf("incorrect transcript scope for %s", user)
			}
		}
		if user == "member" {
			if _, err = chat.Send(ctx, "coder", "second", "again", model); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("sent after revoke: %v", err)
			}
		}
	}
	if calls.Load() != int32(len(users)) {
		t.Fatalf("unexpected transport calls after restart or revocation: %d", calls.Load())
	}
}
