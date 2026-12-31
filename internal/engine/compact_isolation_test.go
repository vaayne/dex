package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
)

func TestUserCompactReceiptIsolationAcrossBots(t *testing.T) {
	t.Parallel()
	// Given two bots in one DataDir with distinguishable settled messages.
	config := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, config)
	refA := coreCreate(t, a, "alpha", coreOptions("echo"))
	refB := coreCreate(t, a, "beta", coreOptions("echo"))
	if refA.ID == refB.ID {
		t.Fatalf("alpha and beta share execution ID %d", refA.ID)
	}
	const alphaMarker = "alpha-only-message-marker"
	const betaMarker = "beta-only-message-marker"
	// Seed a first turn, then exceed default KeepRecentTokens (20k) on a second user message so
	// compaction cuts a non-empty prefix at that later user message and lands a native summary.
	alphaContent := alphaMarker + strings.Repeat(" alpha-context-padding", 4200)
	betaContent := betaMarker + strings.Repeat(" beta-context-padding", 4200)
	coreWait(t, coreSubmit(t, a, refA, "input-alpha-1", "alpha seed", "echo"))
	coreWait(t, coreSubmit(t, a, refB, "input-beta-1", "beta seed", "echo"))
	if out := coreWait(t, coreSubmit(t, a, refA, "input-alpha-2", alphaContent, "echo")); out.Status != "done" {
		t.Fatalf("alpha second submit: %+v", out)
	}
	if out := coreWait(t, coreSubmit(t, a, refB, "input-beta-2", betaContent, "echo")); out.Status != "done" {
		t.Fatalf("beta second submit: %+v", out)
	}

	// When both bots compact with the same request ID and different instructions.
	const requestID = "shared-compact-request"
	const instructionsA = "keep alpha details"
	const instructionsB = "keep beta details"
	input := Input{Options: coreOptions("echo")}
	if err := a.Compact(t.Context(), refA, instructionsA, requestID, input); err != nil {
		t.Fatalf("alpha compact: %v", err)
	}
	if err := a.Compact(t.Context(), refB, instructionsB, requestID, input); err != nil {
		t.Fatalf("beta compact with same request ID: %v", err)
	}
	// Then same-argument replays succeed and changed instructions are rejected per bot.
	if err := a.Compact(t.Context(), refA, instructionsA, requestID, input); err != nil {
		t.Fatalf("alpha replay compact: %v", err)
	}
	if err := a.Compact(t.Context(), refB, instructionsB, requestID, input); err != nil {
		t.Fatalf("beta replay compact: %v", err)
	}
	if err := a.Compact(t.Context(), refA, "changed alpha instructions", requestID, input); err == nil {
		t.Fatal("alpha changed instructions reused the compact request ID")
	}
	if err := a.Compact(t.Context(), refB, "changed beta instructions", requestID, input); err == nil {
		t.Fatal("beta changed instructions reused the compact request ID")
	}

	// Reading beta's execution ID under alpha's BotID is rejected without leaking beta.
	assertForeignHistoryDenied := func(bots *Bots) {
		t.Helper()
		betaOwnHistory, err := bots.History(t.Context(), refB, 1<<60, 100)
		if err != nil {
			t.Fatalf("beta own history: %v", err)
		}
		betaMarkerVisible := false
		for _, item := range betaOwnHistory.Items {
			if strings.Contains(item.Text, betaMarker) {
				betaMarkerVisible = true
				break
			}
		}
		if !betaMarkerVisible {
			t.Fatal("beta history does not expose beta marker before cross-bot check")
		}
		foreignHistory, err := bots.History(t.Context(), Ref{BotID: refA.BotID, ID: refB.ID}, 1<<60, 100)
		if err == nil {
			t.Fatalf("alpha BotID read beta execution ID without error: %+v", foreignHistory.Items)
		}
		for _, item := range foreignHistory.Items {
			if strings.Contains(item.Text, betaMarker) || strings.Contains(item.Output, betaMarker) {
				t.Fatalf("cross-bot History leaked beta content: %+v", item)
			}
		}
	}
	assertForeignHistoryDenied(a)

	// Only a landed native pi.compaction entry projects as Boundary=compaction with empty Status;
	// pending, queued, and outcome-note (failed/nothing) boundaries carry a non-empty Status.
	waitSettledCompactions := func(ctx context.Context, bots *Bots) {
		t.Helper()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		lastStatuses := [2][]string{}
		for {
			allLandedOnce := true
			for i, ref := range []Ref{refA, refB} {
				history, err := bots.History(ctx, ref, 1<<60, 100)
				if err != nil {
					if ctx.Err() != nil {
						t.Fatalf("landed native compactions did not settle before deadline: statuses=%v lastErr=%v", lastStatuses, err)
					}
					t.Fatalf("history for %s: %v", ref.BotID, err)
				}
				landed := 0
				statuses := []string{}
				for _, item := range history.Items {
					if item.Boundary == "compaction" {
						statuses = append(statuses, fmt.Sprintf("%s(status=%q)", item.Kind, item.Status))
						if item.Status == "" {
							landed++
						}
					}
				}
				lastStatuses[i] = statuses
				if len(statuses) > 1 {
					t.Fatalf("duplicate compaction boundaries for %s: %v", ref.BotID, statuses)
				}
				if len(statuses) != 1 || landed != 1 {
					allLandedOnce = false
				}
			}
			if allLandedOnce {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("landed native compactions not settled once per bot: statuses=%v err=%v", lastStatuses, ctx.Err())
			case <-tick.C:
			}
		}
	}

	// Both compactions settle with exactly one compaction each before restart.
	waitCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	waitSettledCompactions(waitCtx, a)

	// When the engine closes and reopens on the same DataDir, replays remain idempotent.
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	reopened := coreEngine(t, config)
	if err := reopened.Compact(t.Context(), refA, instructionsA, requestID, input); err != nil {
		t.Fatalf("restart alpha replay compact: %v", err)
	}
	if err := reopened.Compact(t.Context(), refB, instructionsB, requestID, input); err != nil {
		t.Fatalf("restart beta replay compact: %v", err)
	}
	reopenWaitCtx, reopenCancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer reopenCancel()
	waitSettledCompactions(reopenWaitCtx, reopened)
	assertForeignHistoryDenied(reopened)
}

func TestUserMigratedV4CompactReceiptReplaysOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, filteredMigrationsFS(t, "20261231100000_single_database.sql"))
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('alpha','Alpha','faux','echo',1)`,
		`INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (10,'alpha','conversation'),(60,'alpha','task'),(30,'alpha','document')`,
		`INSERT INTO exec_conversations(id,owner_conversation_id,owner_task_id,record) VALUES (10,NULL,NULL,'{"id":10}')`,
		`INSERT INTO exec_tasks(id,conversation_id,kind,status,abort_requested,background,record) VALUES (60,10,'pi.compaction','terminal',0,0,'{"id":60,"conversationId":10}')`,
		`INSERT INTO exec_documents(id,kind,family,key_value,scope_kind,owner_id,created_at,retired_at,record) VALUES (30,'dex.compact.receipt',1,'same','session',0,1,NULL,'{"id":30,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"},"createdAt":1}')`,
		`INSERT INTO exec_document_revisions(document_id,seq,kind,version,content) VALUES (30,1,'base',1,'{"taskId":60,"conversationId":10,"instructions":"keep alpha"}')`,
	} {
		if _, err := raw.ExecContext(t.Context(), stmt); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// Migrate the v4 store to v5 and verify the receipt key was namespaced once.
	upgraded, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	var keyValue string
	if err := upgraded.QueryRowContext(t.Context(), `SELECT key_value FROM exec_documents WHERE id=30`).Scan(&keyValue); err != nil || keyValue != "5:alphasame" {
		_ = upgraded.Close()
		t.Fatalf("migrated receipt key = %q, want 5:alphasame (%v)", keyValue, err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}

	a := coreEngine(t, Config{DataDir: dir, Home: t.TempDir()})
	ref := Ref{BotID: "alpha", ID: 10}
	input := Input{Options: coreOptions("echo")}
	qdb, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer qdb.Close()
	countCompactions := func() int {
		t.Helper()
		var n int
		if err := qdb.QueryRowContext(t.Context(), `SELECT count(*) FROM exec_tasks WHERE kind='pi.compaction'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := countCompactions(); n != 1 {
		t.Fatalf("before replay compaction tasks = %d, want 1", n)
	}
	// Same-argument replay matches the migrated receipt and creates no new task.
	if err := a.Compact(t.Context(), ref, "keep alpha", "same", input); err != nil {
		t.Fatalf("migrated compact replay: %v", err)
	}
	if err := a.Compact(t.Context(), ref, "keep alpha", "same", input); err != nil {
		t.Fatalf("second migrated compact replay: %v", err)
	}
	if n := countCompactions(); n != 1 {
		t.Fatalf("after same-argument replay compaction tasks = %d, want 1", n)
	}
	// Changed instructions with the migrated request ID are rejected.
	if err := a.Compact(t.Context(), ref, "changed instructions", "same", input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("changed instructions error = %v, want ErrInvalidInput", err)
	}
	if n := countCompactions(); n != 1 {
		t.Fatalf("after changed-instructions rejection compaction tasks = %d, want 1", n)
	}
	// A fresh request ID still creates a compaction task (counting control).
	if err := a.Compact(t.Context(), ref, "keep alpha", "fresh-request", input); err != nil {
		t.Fatalf("fresh compact: %v", err)
	}
	if n := countCompactions(); n != 2 {
		t.Fatalf("after fresh compact request tasks = %d, want 2", n)
	}
	// Let the control compaction finish before cleanup closes the engine.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		var running int
		if err := qdb.QueryRowContext(ctx, `SELECT count(*) FROM exec_tasks WHERE kind='pi.compaction' AND status <> 'terminal'`).Scan(&running); err != nil {
			t.Fatal(err)
		}
		if running == 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("control compaction did not finish: %v", ctx.Err())
		case <-tick.C:
		}
	}
}

func filteredMigrationsFS(t *testing.T, last string) fs.FS {
	t.Helper()
	dir := t.TempDir()
	entries, err := os.ReadDir("../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() > last {
			continue
		}
		data, err := os.ReadFile(filepath.Join("../db/migrations", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return os.DirFS(dir)
}
