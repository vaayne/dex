package db_test

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/task"
)

func TestUserKeepsOldExternalLeaseHistoryWithoutItsAuthority(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	legacy, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool { return name < "20261212120000_task_delivery_scope.sql" }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Up(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	deadline := now.Add(time.Minute).UnixMilli()
	const bearer = task.TaskTokenPrefix + "synthetic-upgrade-fixture"
	if _, err := old.ExecContext(ctx, `INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('fixture','Fixture','faux','echo',1);
	INSERT INTO tasks (id, assignee_bot_id, title, number, status, created_at, updated_at) VALUES ('old','fixture','Legacy lease',1,'in_progress',1,1);`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `INSERT INTO task_external_runs (id,task_id,bot_id,harness,started_at,lease_expires_at) VALUES ('lease','old','fixture','test',2,?)`, deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `INSERT INTO task_execution_tokens (token_hash,task_id,execution_id,lease_epoch,created_at) VALUES (?,'old','lease',1,2)`, fmt.Sprintf("%x", sha256.Sum256([]byte(bearer)))); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = upgraded.Close() }()
	svc := task.New(upgraded, nil)
	if _, err := svc.PostEntry(ctx, task.Owner, task.OriginUser, "old", task.PostEntryParams{Kind: "note", Content: "New private Timeline"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExternalReadTask(ctx, bearer, 0, 0); !errors.Is(err, task.ErrClaimLost) {
		t.Fatalf("legacy token read a new Timeline: %v", err)
	}
	if _, err := svc.ExternalHeartbeat(ctx, bearer, task.ExternalHeartbeat{}); !errors.Is(err, task.ErrClaimLost) {
		t.Fatalf("legacy token renewed: %v", err)
	}
	if _, err := svc.ExternalPostEntry(ctx, bearer, task.PostEntryParams{Kind: "note", Content: "old write"}); !errors.Is(err, task.ErrClaimLost) {
		t.Fatalf("legacy token wrote: %v", err)
	}
	if err := svc.ExtendActiveLeasesOnStartup(ctx, now, time.Hour); err != nil {
		t.Fatal(err)
	}
	row, err := sqlc.New(upgraded).GetExternalExecution(ctx, "lease")
	if err != nil || row.State != "stale" || row.Generation != 0 || row.LeaseExpiresAt.Int64 != deadline {
		t.Fatalf("preserve history, not grant: %+v, %v", row, err)
	}
	if _, err := svc.ResumeExternalExecution(ctx, task.Owner, task.OriginUser, "lease", task.ExternalParams{}); !errors.Is(err, task.ErrConflict) {
		t.Fatalf("old lease resumed: %v", err)
	}
}
