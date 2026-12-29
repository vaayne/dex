package account

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

func TestAccountMemoryToolsRecheckGrantAfterRecovery(t *testing.T) {
	for _, revoked := range []string{"bot", "provider"} {
		t.Run(revoked, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			tool, args := "memory_write", `{"path":"review.md","content":"obsolete"}`
			if revoked == "provider" {
				tool, args = "memory_edit", `{"path":"review.md","edits":[{"oldText":"initial","newText":"obsolete"}]}`
			}
			entered := make(chan durable.TaskID, 1)
			root := t.TempDir()
			conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO users (id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','coder',1);
				INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable) VALUES ('coder','Coder','faux','direct','owner',1,1);
				INSERT INTO providers (id,name,api,base_url,models,created_at,shareable,owner_id)
				VALUES ('faux','Fixture','openai-completions','https://fixture.invalid','direct',1,1,'owner')`); err != nil {
				t.Fatal(err)
			}
			change := func(kind, id string, allowed bool) {
				t.Helper()
				if err := (Grant{Actor: "owner", User: "member", Kind: kind, ID: id}).Set(ctx, conn, allowed); err != nil {
					t.Fatal(err)
				}
			}
			change("bot", "coder", true)
			change("provider", "faux", true)
			q := sqlc.New(conn)
			runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: "member", BotID: "coder"})
			if err != nil {
				t.Fatal(err)
			}
			model := engine.ModelRef{Provider: "faux", ModelID: "direct"}
			options := engine.Options{Model: model, ThinkingLevel: "off"}
			pin := func() string {
				t.Helper()
				grant, err := pinChatAuthorization(ctx, q, "member", "coder", runtime, model, runnerGrant{})
				if err != nil {
					t.Fatal(err)
				}
				return grant
			}
			config := engine.Config{DataDir: root, Home: t.TempDir(), FakeModel: true, BaseEnv: map[string]string{"PATH": "/usr/bin:/bin"},
				ChatClient: func(ctx context.Context, runtime string, model engine.ModelRef, grant string) *http.Client {
					if authorizeChatModel(ctx, q, "member", runtime, model, grant) != nil {
						return nil
					}
					return http.DefaultClient
				}}
			open := func() *engine.Bots {
				t.Helper()
				bots, err := engine.New(config)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := bots.Close(context.WithoutCancel(ctx)); err != nil {
						t.Error(err)
					}
				})
				return bots
			}
			wait := func(sub *engine.Submission) engine.Outcome {
				t.Helper()
				outcome, err := sub.Wait(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return outcome
			}
			config.AccountTools = func(string) []*engine.Extension {
				return []*engine.Extension{{Name: "hold-unstarted-memory", Hooks: []durable.HookRegistration{
					harness.Hook(harness.ToolTask, &harness.ToolHooks{BeforeTool: func(ctx context.Context, call harness.ToolHookCall, api harness.HookAPI) (*harness.BeforeToolResult, error) {
						if call.Name == tool {
							entered <- api.TaskID()
							<-ctx.Done()
						}
						return nil, nil
					}}),
				}}}
			}
			bots := open()
			ref, err := bots.Create(ctx, runtime, options)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "memory", "review.md")
			if tool == "memory_edit" {
				if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			discover, err := bots.Submit(ctx, ref, engine.Input{Options: options, RequestID: "discover", Kind: "message", Origin: "web",
				Content: `tool_search {"query":"memory"}`, ChatGrant: pin()})
			if err != nil {
				t.Fatal(err)
			}
			if got := wait(discover); got.Status != "done" {
				t.Fatalf("discover memory tools: %+v", got)
			}
			input := engine.Input{Options: options, RequestID: "original", Kind: "message", Origin: "web",
				Content: tool + " " + args, ChatGrant: pin()}
			original, err := bots.Submit(ctx, ref, input)
			if err != nil {
				t.Fatal(err)
			}
			var toolID durable.TaskID
			select {
			case toolID = <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			checkOriginalFile := func(stage string) {
				t.Helper()
				got, err := os.ReadFile(path)
				if (tool == "memory_write" && !errors.Is(err, os.ErrNotExist)) ||
					(tool == "memory_edit" && (err != nil || string(got) != "initial")) {
					t.Fatalf("%s: obsolete tool %d changed memory: %q, %v", stage, toolID, got, err)
				}
			}
			checkOriginalFile("before the tool starts")
			if err := bots.Close(ctx); err != nil {
				t.Fatal(err)
			}
			id := "coder"
			if revoked == "provider" {
				id = "faux"
			}
			change(revoked, id, false)
			change(revoked, id, true)
			config.AccountTools = nil
			reopened := open()
			replay, err := reopened.Submit(ctx, ref, input)
			if err != nil || replay.ID != original.ID {
				t.Fatalf("resume original receipt: %v, %v", replay, err)
			}
			got := wait(replay)
			checkOriginalFile("after recovery")
			if got.Status != "unanswered" || got.Answer != "" {
				t.Fatalf("obsolete receipt: %+v", got)
			}
			history, err := reopened.History(ctx, ref, 1<<62, 100)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(history.Items, func(item engine.Item) bool {
				return item.Kind == "tool" && item.Name == tool && item.Status == "error" &&
					strings.Contains(item.Output, "the input no longer has access to the model")
			}) {
				t.Fatal("original persisted tool had no authorization rejection")
			}
			input.RequestID, input.ChatGrant = "fresh", pin()
			input.Content = `memory_write {"path":"review.md","content":"fresh"}`
			fresh, err := reopened.Submit(ctx, ref, input)
			if err != nil {
				t.Fatal(err)
			}
			if got := wait(fresh); got.Status != "done" {
				t.Fatalf("new receipt: %+v", got)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "fresh" {
				t.Fatalf("new tool file: %q, %v", got, err)
			}
			if revoked == "bot" {
				uploadDir := filepath.Join(root, "agents", runtime, "workspace", "uploads", "fixture")
				if err := os.MkdirAll(uploadDir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(uploadDir, "note.txt"), []byte("private attachment"), 0600); err != nil {
					t.Fatal(err)
				}
				for _, read := range []struct{ id, content, want string }{
					{"read-memory", `memory_read {"path":"review.md"}`, "fresh"},
					{"search-memory", `memory_search {"query":"fresh","path":"review.md"}`, "fresh"},
					{"read-upload", `read {"path":"uploads/fixture/note.txt"}`, "private attachment"},
				} {
					input.RequestID, input.Content = read.id, read.content
					sub, err := reopened.Submit(ctx, ref, input)
					if err != nil {
						t.Fatal(err)
					}
					if got := wait(sub); got.Status != "done" || !strings.Contains(got.Answer, read.want) {
						t.Fatalf("%s: %+v", read.id, got)
					}
				}
			}
		})
	}
}
