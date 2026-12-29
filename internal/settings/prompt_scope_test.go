package settings_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/settings"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserPromptToolsUseTheInitiatingSessionsUser(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable)
		  VALUES ('shared','Shared','','','owner',1,1);
		INSERT INTO users (id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','shared',1);
		INSERT INTO bot_workspaces (user_id,bot_id,runtime_id) VALUES ('member','shared','member-shared');
		INSERT INTO resource_grants (kind,resource_id,user_id,granted_by,created_at) VALUES ('bot','shared','member','owner',1);
		INSERT INTO prompts (id,name,body,user_id) VALUES ('owner-marker','same','owner private body','owner');
	`); err != nil {
		t.Fatal(err)
	}

	prefs := settings.New(conn, nil, nil, nil)
	bots, err := engine.New(engine.Config{
		DataDir: root, Home: t.TempDir(), Vault: vaulttest.Open(t, conn, root), FakeModel: true,
		Extensions: func(_ context.Context, runtime engine.ExtensionRuntime) engine.ExtensionSet {
			return engine.ExtensionSet{Before: map[string][]*engine.Extension{
				"vault": {prefs.PromptTools(runtime.BotID, runtime.CLITools)},
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer closeCancel()
		if err := bots.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})

	options := engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "tool"}, ThinkingLevel: "off"}
	ref, err := bots.Create(ctx, "member-shared", options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO sessions (id,user_id,bot_id,channel_key,execution_id,created_at)
		  VALUES (1,'member','shared','main',?,1);
	`, ref.ID); err != nil {
		t.Fatal(err)
	}
	run := func(id, text string) string {
		t.Helper()
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO submissions (user_id, id,session_id,content,status,created_at,source,origin)
			  VALUES ('member', ?,1,?,'pending',1,'user','web');
		`, id, text); err != nil {
			t.Fatal(err)
		}
		sub, err := bots.Submit(ctx, ref, engine.Input{RequestID: id, Content: text, Kind: "message", Origin: "web", Options: options})
		if err != nil {
			t.Fatal(err)
		}
		outcome, err := sub.Wait(ctx)
		if err != nil || outcome.Status != "done" {
			t.Fatalf("Prompt tool %q: %+v, %v", id, outcome, err)
		}
		return outcome.Answer
	}

	if answer := run("list-before", "prompt_list {}"); !strings.HasPrefix(answer, "tool: ") || strings.Contains(answer, "owner-marker") {
		t.Errorf("member received another user's Prompt: %q", answer)
	}
	if answer := run("member-create", `prompt_create {"name":"same","body":"member private body"}`); !strings.HasPrefix(answer, "tool: ") {
		t.Fatalf("member's Prompt creation: %q", answer)
	}
	q := sqlc.New(conn)
	member, err := q.ListPrompts(ctx, "member")
	if err != nil || len(member) != 1 || member[0].Name != "same" {
		t.Fatalf("member's same-name Prompt: %+v, %v", member, err)
	}
	owner, err := q.GetPrompt(ctx, sqlc.GetPromptParams{UserID: "owner", ID: "owner-marker"})
	if err != nil || owner.Body != "owner private body" {
		t.Fatalf("owner's Prompt changed: %+v, %v", owner, err)
	}
	if answer := run("list-after", "prompt_list {}"); !strings.Contains(answer, member[0].ID) || strings.Contains(answer, owner.ID) {
		t.Fatalf("member's Prompt list: %q", answer)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE resource_grants SET revoked_at=2 WHERE kind='bot' AND user_id='member'"); err != nil {
		t.Fatal(err)
	}
	if answer := run("revoked-create", `prompt_create {"name":"revoked","body":"must not persist"}`); !strings.HasPrefix(answer, "tool error: ") {
		t.Fatalf("revoked Session could create a Prompt: %q", answer)
	}
	if rows, err := q.ListPrompts(ctx, "member"); err != nil || len(rows) != 1 || rows[0].ID != member[0].ID {
		t.Fatalf("tool changed the member's Prompt library after revocation: %+v, %v", rows, err)
	}
}
