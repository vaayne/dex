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
	"strings"
	"testing"
	"time"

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
	for _, dir := range []string{root, filepath.Join(root, "users", "member")} {
		memory := filepath.Join(dir, "memory")
		if err := os.MkdirAll(memory, 0700); err != nil {
			t.Fatal(err)
		}
		marker := "private-" + filepath.Base(dir)
		if err := os.WriteFile(filepath.Join(memory, "MEMORY.md"), []byte(marker), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sample" {
			t.Error("wrong account")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		prompt := string(body)
		member := strings.Contains(prompt, `"content":"member"`)
		if !strings.Contains(prompt, "memory_read") || strings.Contains(prompt, "private-member") != member || strings.Contains(prompt, "private-"+filepath.Base(root)) == member {
			t.Error("incorrect private memory or tool scope")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"test-api\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"API reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	_, err = conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','member',1);
 INSERT INTO bots(id,name,model_provider,model_id,shareable,created_at) VALUES('coder','Coder','','',1,1);
 INSERT INTO providers(id,name,api,models,base_url,api_key,created_at,shareable) VALUES('sample','Sample','openai-completions','test-api',?,'sample',1,1)`, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	grant := Grant{Actor: "owner", User: "member", Kind: "bot", ID: "coder"}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	provider := Grant{Actor: "owner", User: "member", Kind: "provider", ID: "sample"}
	if err = provider.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	model := engine.ModelRef{Provider: "sample", ModelID: "test-api"}
	for _, user := range []string{"owner", "member"} {
		chat, err := openChat(conn, root, user, srv.Client().Transport)
		if err != nil {
			t.Fatal(err)
		}
		defer chat.Close(ctx)
		before, err := chat.History(ctx, "coder", math.MaxInt64, 100)
		if err != nil || len(before.Items) != 0 {
			t.Fatalf("private history: %v %d", err, len(before.Items))
		}
		submission, err := chat.Send(ctx, "coder", "request", user, model)
		if err != nil {
			t.Fatal(err)
		}
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		outcome, err := submission.Wait(wait)
		cancel()
		if err != nil || outcome.Answer != "API reply" {
			t.Fatalf("answer: %v %+v", err, outcome)
		}
		if user == "member" {
			if err = grant.Set(ctx, conn, false); err != nil {
				t.Fatal(err)
			}
			if _, err = chat.Send(ctx, "coder", "second", "again", model); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("sent after revoke: %v", err)
			}
		}
		after, err := chat.History(ctx, "coder", math.MaxInt64, 100)
		if err != nil || len(after.Items) == 0 {
			t.Fatalf("missing history: %v", err)
		}
	}
}
