package engine

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	datadb "github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/host/sysops"
)

func TestUserConcurrentBotsShareDatabase(t *testing.T) {
	t.Parallel()
	a := coreEngine(t, Config{})
	var wg sync.WaitGroup
	var refs [2]Ref
	for i, bot := range []string{"alpha", "beta"} {
		wg.Go(func() {
			ref, err := a.Create(t.Context(), bot, coreOptions("echo"))
			if err != nil {
				t.Error(err)
				return
			}
			refs[i] = ref
		})
	}
	wg.Wait()
	if refs[0].ID == refs[1].ID {
		t.Fatalf("duplicate execution IDs %v", refs)
	}
	for _, ref := range refs {
		if _, err := os.Stat(filepath.Join(a.config.DataDir, "agents", ref.BotID, "state.sqlite")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("legacy file %v", err)
		}
		wg.Go(func() {
			sub, err := a.Submit(t.Context(), ref, Input{RequestID: "same", Kind: "message", Origin: "web", Content: ref.BotID, Options: coreOptions("echo")})
			if err != nil {
				t.Error(err)
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			out, err := sub.Wait(ctx)
			if err != nil || out.Answer != "echo: "+ref.BotID {
				t.Error(out, err)
			}
		})
	}
	wg.Wait()
	if err := a.CloseBot(t.Context(), "alpha"); err != nil {
		t.Fatal(err)
	}
	coreWait(t, coreSubmit(t, a, refs[1], "next", "continue", "echo"))
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	b := coreEngine(t, Config{DataDir: a.config.DataDir})
	for i, ref := range refs {
		r, err := b.RecoveryOutcome(t.Context(), ref, "same")
		if err != nil || r.State != RecoverySettled {
			t.Fatalf("%+v %v", r, err)
		}
		ref.BotID = refs[1-i].BotID
		r, err = b.RecoveryOutcome(t.Context(), ref, "same")
		if err != nil || r.State != RecoveryAbsent {
			t.Fatalf("foreign %+v %v", r, err)
		}
	}
}

func TestUserRestoresExecutionAndRollsBackBotDeletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := coreEngine(t, Config{})
	dir := a.config.DataDir
	db := testControlDB(t, dir)
	var refs []Ref
	for _, bot := range []string{"alpha", "beta"} {
		seedEngineBot(t, db, bot)
		ref := coreCreate(t, a, bot, coreOptions("echo"))
		refs = append(refs, ref)
		coreWait(t, coreSubmit(t, a, ref, "request", bot, "echo"))
	}
	info, err := sysops.BackupDatabase(ctx, db, dir, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	restore := t.TempDir()
	if err := os.Rename(filepath.Join(sysops.BackupsDir(dir), info.Name), filepath.Join(restore, "control.sqlite")); err != nil {
		t.Fatal(err)
	}
	restored := coreEngine(t, Config{DataDir: restore})
	for _, ref := range refs {
		r, err := restored.RecoveryOutcome(ctx, ref, "request")
		if err != nil || r.Outcome.Answer != "echo: "+ref.BotID {
			t.Fatalf("restored %v %+v %v", ref, r, err)
		}
	}
	if err := a.CloseBot(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := datadb.DeleteBotData(ctx, tx, datadb.DeleteBotOptions{BotID: "alpha", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM exec_entries WHERE conversation_id=?", refs[0].ID).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM exec_record_ids WHERE id=?", refs[0].ID).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO exec_record_ids SELECT * FROM exec_record_ids"); err == nil {
		t.Fatal("expected ID collision")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if history, err := a.History(ctx, refs[0], math.MaxInt64, 10); err != nil || len(history.Items) != 2 {
		t.Fatal(history, err)
	}
	if err := a.CloseBot(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	tx2, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := datadb.DeleteBotData(ctx, tx2, datadb.DeleteBotOptions{BotID: "alpha", Now: time.Now()}); err != nil {
		_ = tx2.Rollback()
		t.Fatal(err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM exec_record_ids WHERE id=?", refs[0].ID).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if got := coreWait(t, coreSubmit(t, a, refs[1], "again", "alive", "echo")); got.Answer != "echo: alive" {
		t.Fatal(got)
	}
}
