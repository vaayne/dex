package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserCanRetryAnOperationWithTheSameKeyAsAnotherUser(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at)
		  VALUES ('shared','Shared','','','owner',1);
		INSERT INTO users (id,name,role,default_bot_id,created_at)
		  VALUES ('member','Member','user','shared',1);
		INSERT INTO sessions (id,user_id,bot_id,channel_key,created_at)
		  VALUES (1,'owner','shared','main',1),(2,'member','shared','main',1);
	`); err != nil {
		t.Fatal(err)
	}

	q := sqlc.New(conn)
	request := sqlc.CreateOperationParams{Key: "same", UserID: "owner", SessionID: 1, BotID: "shared", Action: "compact", Result: "{}"}
	if n, err := q.CreateOperation(ctx, request); err != nil || n != 1 {
		t.Fatalf("owner operation: %d, %v", n, err)
	}
	if _, err := q.GetOperation(ctx, sqlc.GetOperationParams{UserID: "member", Key: request.Key}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("member read the owner's operation: %v", err)
	}
	request.UserID = "member"
	if _, err := q.CreateOperation(ctx, request); err == nil {
		t.Fatal("member wrote an operation for the owner's Session")
	}
	request.SessionID = 2
	request.Result = "{\"personal\":true}"
	if n, err := q.CreateOperation(ctx, request); err != nil || n != 1 {
		t.Fatalf("member operation: %d, %v", n, err)
	}
	if n, err := q.CreateOperation(ctx, request); err != nil || n != 0 {
		t.Fatalf("same-user retry: %d, %v", n, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	q = sqlc.New(reopened)
	owner, err := q.GetOperation(ctx, sqlc.GetOperationParams{UserID: "owner", Key: request.Key})
	if err != nil || owner.SessionID != 1 || owner.Result != "{}" {
		t.Fatalf("owner operation after reload: %+v, %v", owner, err)
	}
	member, err := q.GetOperation(ctx, sqlc.GetOperationParams{UserID: "member", Key: request.Key})
	if err != nil || member.SessionID != 2 || member.Result != request.Result {
		t.Fatalf("member operation after reload: %+v, %v", member, err)
	}
}
