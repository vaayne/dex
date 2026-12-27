package account

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserKeepsPrivateHistoryAfterRevocation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `
 INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('a','A','user','private',1),('b','B','user','other',2);
 INSERT INTO bots(id,name,model_provider,model_id,owner_id,shareable,created_at) VALUES('private','A','','','a',1,1);
 INSERT INTO runners(id,name,kind,owner_id,shareable,created_at,updated_at) VALUES('machine','Machine','runner','a',1,1,1);`)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if _, err = q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: "owner", BotID: "private"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("admin read history: %v", err)
	}
	g := Grant{Actor: "a", User: "b", Kind: "bot", ID: "private"}
	if err = g.Set(ctx, conn, true); !errors.Is(err, ErrDenied) {
		t.Fatalf("creator granted access: %v", err)
	}
	g.Actor = "owner"
	if err = g.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	ref := sqlc.ExecutionWorkspaceParams{UserID: "b", BotID: "private"}
	runtime, err := q.ExecutionWorkspace(ctx, ref)
	if err != nil || runtime == "" || runtime == "private" {
		t.Fatalf("shared runtime: %q %v", runtime, err)
	}
	if err = g.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	if _, err = q.ExecutionWorkspace(ctx, ref); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("continued execution: %v", err)
	}
	if id, err := q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams(ref)); err != nil || id != runtime {
		t.Fatalf("lost history: %q %v", id, err)
	}
	g.Kind, g.ID = "runner", "machine"
	if err = g.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	check := func(user string, allow bool) {
		t.Helper()
		_, err := q.ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: user, RunnerID: g.ID})
		if allow && err != nil || !allow && !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("runner access for %s: %v", user, err)
		}
	}
	check("a", false)
	check("b", true)
	if err = g.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	check("a", false)
	check("b", false)
	if err = g.Set(ctx, conn, true); !errors.Is(err, ErrDenied) {
		t.Fatalf("assigned before cleanup: %v", err)
	}
}
