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
 INSERT INTO bots(id,name,model_provider,model_id,owner_id,shareable,created_at) VALUES('private','A','','','a',1,1);`)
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

}

func TestUserCannotReuseQuarantinedRunner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	open := func() *sql.DB {
		c, err := db.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	conn, other := open(), open()
	exec := func(s string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('b','B','user','b',1),('c','C','user','c',1);
	INSERT INTO runners(id,name,kind,shareable,cleanup_required,created_at,updated_at) VALUES('r','R','runner',1,1,1,1);
	INSERT INTO resource_grants(kind,resource_id,user_id,granted_by,created_at,revoked_at)
	VALUES('runner','r','b','owner',1,2)`)
	denyAll := func() {
		t.Helper()
		for _, user := range []string{"owner", "b", "c"} {
			if _, err := sqlc.New(conn).ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: user, RunnerID: "r"}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("quarantined runner for %s: %v", user, err)
			}
		}
	}
	denyAll()
	for _, stmt := range []string{
		"INSERT INTO resource_grants(kind,resource_id,user_id,granted_by,created_at) VALUES('runner','r','c','owner',3)",
		"UPDATE resource_grants SET revoked_at=NULL",
		"UPDATE runners SET cleanup_required=0 WHERE id='r'",
		"UPDATE runners SET id='new' WHERE id='r'",
		"DELETE FROM runners WHERE id='r'",
		"INSERT OR REPLACE INTO runners(id,name,kind,shareable,created_at,updated_at) VALUES('r','R','runner',1,1,1)",
	} {
		if _, err := other.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("bypassed quarantine: %s", stmt)
		}
	}
	denyAll()
}

func TestUserNeedsFreshGrantForRecreatedResource(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('b','B','user','b',1)"); err != nil {
		t.Fatal(err)
	}
	for kind, create := range map[string]string{
		"bot":      "INSERT INTO bots(id,name,model_provider,model_id,shareable,created_at) VALUES('old','Old','','',1,1)",
		"provider": "INSERT INTO providers(id,name,api,base_url,api_key,models,shareable,created_at) VALUES('old','Old','openai-responses','','','',1,1)",
	} {
		g := Grant{Actor: "owner", Kind: kind, ID: "old", User: "b"}
		for _, stmt := range []string{create, "DELETE FROM " + kind + "s WHERE id='old'; " + create} {
			if _, err = conn.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
			if err = g.Set(ctx, conn, true); err != nil {
				t.Fatalf("%s needs a fresh grant: %v", kind, err)
			}
		}
	}
}

func TestUserCannotAssignRunnerWithoutVerifiedCleanup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, `
		INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES('b','B','user','b',1);
		INSERT INTO runners(id,name,kind,created_at,updated_at) VALUES('r','R','runner',1,1);
	`); err != nil {
		t.Fatal(err)
	}
	if err = ChangeSharing(ctx, conn, "owner", "runner", "r", "share"); err != nil {
		t.Fatal(err)
	}
	g := Grant{Actor: "owner", Kind: "runner", ID: "r", User: "b"}
	if err = g.Set(ctx, conn, true); !errors.Is(err, ErrRunnerCleanup) {
		t.Fatalf("first assignment without verified cleanup: %v", err)
	}
	q := sqlc.New(conn)
	if _, err = q.ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: "owner", RunnerID: "r"}); err != nil {
		t.Fatalf("runner lost its owner before a handoff: %v", err)
	}
	if _, err = q.ExecutionRunner(ctx, sqlc.ExecutionRunnerParams{UserID: "b", RunnerID: "r"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("member can use the runner without verified cleanup: %v", err)
	}
}
