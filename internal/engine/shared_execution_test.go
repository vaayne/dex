package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	datadb "github.com/vaayne/dex/internal/db"
)

func attachTestOwner(ctx context.Context, t *testing.T, a *Bots, path string, id durable.ConversationID, botID string, store durable.Storage, h harness.Harness) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, ownersDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT OR REPLACE INTO conversation_owners(conversation_id, bot_id, created_at) VALUES (?, ?, 1)`, int64(id), botID); err != nil {
		t.Fatal(err)
	}
	a.control = conn
	a.store = store
	a.sharedHarness = h
}

func addPendingGenerationTask(t *testing.T, h harness.Harness, id durable.ConversationID) durable.TaskID {
	t.Helper()
	ctx := t.Context()
	conv, err := h.Conversation(ctx, id)
	if err != nil || conv == nil {
		t.Fatalf("orphan conversation %d: %v", id, err)
	}
	result, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
		return tx.CreateTask(harness.GenerationTask, durable.JSONObject{}, durable.TaskOptions{
			Ownership:      durable.TaskOwnership{Kind: durable.TaskOwnedByConversation},
			ConversationID: &id,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return result.(durable.TaskID)
}

func TestUserFailedOwnerBindLeavesOrphanUnrecovered(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"create", "fork"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var mu sync.Mutex
			opens := map[string]int{}
			config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: func(_ context.Context, rt ExtensionRuntime) ExtensionSet {
				mu.Lock()
				opens[rt.BotID]++
				mu.Unlock()
				return ExtensionSet{}
			}}
			countOpens := func(id string) int {
				mu.Lock()
				defer mu.Unlock()
				return opens[id]
			}
			resetOpens := func() {
				mu.Lock()
				clear(opens)
				mu.Unlock()
			}
			a := coreEngine(t, config)
			ownerBot, source := "ghost", Ref{}
			if mode == "fork" {
				ownerBot = "alpha"
				source = coreCreate(t, a, ownerBot, coreOptions("echo"))
				coreWait(t, coreSubmit(t, a, source, "source", "source", "echo"))
			}
			if _, _, err := a.ensureShared(ctx); err != nil {
				t.Fatal(err)
			}
			condition := "NEW.bot_id='ghost'"
			if mode == "fork" {
				condition = fmt.Sprintf("NEW.bot_id='alpha' AND NEW.conversation_id <> %d", source.ID)
			}
			if _, err := a.control.ExecContext(ctx, `CREATE TRIGGER fail_owner BEFORE INSERT ON conversation_owners WHEN `+condition+` BEGIN SELECT RAISE(ABORT,'owner bind failed'); END`); err != nil {
				t.Fatal(err)
			}
			if mode == "create" {
				if _, err := a.Create(ctx, ownerBot, coreOptions("echo")); err == nil || !strings.Contains(err.Error(), "owner bind failed") {
					t.Fatalf("Create error = %v", err)
				}
			} else {
				if _, _, err := a.Fork(ctx, source, 0, false, nil); err == nil || !strings.Contains(err.Error(), "owner bind failed") {
					t.Fatalf("Fork error = %v", err)
				}
			}
			var orphan int64
			if err := a.control.QueryRowContext(ctx, `SELECT id FROM exec_conversations WHERE id NOT IN (SELECT conversation_id FROM conversation_owners) ORDER BY id DESC LIMIT 1`).Scan(&orphan); err != nil {
				t.Fatalf("orphan conversation missing: %v", err)
			}
			taskID := addPendingGenerationTask(t, a.sharedHarness, durable.ConversationID(orphan))
			if _, err := a.control.ExecContext(ctx, `DROP TRIGGER fail_owner`); err != nil {
				t.Fatal(err)
			}
			if err := a.Close(ctx); err != nil {
				t.Fatal(err)
			}
			resetOpens()
			b := coreEngine(t, config)
			b.HoldScheduling()
			outcome, err := b.RecoveryOutcome(ctx, Ref{BotID: ownerBot, ID: orphan}, "none")
			if err != nil || outcome.State != RecoveryAbsent {
				t.Fatalf("orphan recovery = %+v, %v", outcome, err)
			}
			if err := b.StartScheduling(ctx); err != nil {
				t.Fatal(err)
			}
			beta := coreCreate(t, b, "beta", coreOptions("echo"))
			if got := coreWait(t, coreSubmit(t, b, beta, "alive", "normal work", "echo")); got.Answer != "echo: normal work" {
				t.Fatalf("normal work after reopen: %+v", got)
			}
			task, err := b.sharedHarness.GetTask(ctx, taskID)
			if err != nil || task == nil || task.State.Status != durable.TaskPending {
				t.Fatalf("orphan task after reopen = %+v, %v", task, err)
			}
			inspection, err := b.sharedHarness.Inspect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			blocked := ""
			for _, item := range inspection.Tasks {
				if item.Record.ID == taskID {
					blocked = item.Blocked
				}
			}
			if blocked != "dependency_unavailable" {
				t.Fatalf("orphan task blocked = %q; inspection=%+v", blocked, inspection)
			}
			if _, err := b.History(ctx, Ref{BotID: ownerBot, ID: orphan}, 1<<60, 100); !errors.Is(err, ErrNotFound) {
				t.Fatalf("orphan history error = %v", err)
			}
			if n := countOpens(ownerBot); n != 0 {
				t.Fatalf("orphan owner opened resources %d times after restart", n)
			}
			if countOpens("beta") == 0 {
				t.Fatal("normal Bot did not open resources")
			}
		})
	}
}

func TestUserRejectsForeignRef(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var mu sync.Mutex
	opens := map[string]int{}
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: func(_ context.Context, rt ExtensionRuntime) ExtensionSet {
		mu.Lock()
		opens[rt.BotID]++
		mu.Unlock()
		return ExtensionSet{}
	}}
	a := coreEngine(t, config)
	ref := coreCreate(t, a, "alpha", coreOptions("echo"))
	coreWait(t, coreSubmit(t, a, ref, "done", "hello", "echo"))
	before, err := a.History(ctx, ref, 1<<60, 100)
	if err != nil {
		t.Fatal(err)
	}
	foreign := Ref{BotID: "beta", ID: ref.ID}
	checks := []struct {
		name string
		call func() error
	}{
		{"history", func() error { _, err := a.History(ctx, foreign, 1<<60, 100); return err }},
		{"detail", func() error { _, err := a.Detail(ctx, foreign, 1, "x"); return err }},
		{"submit", func() error {
			_, err := a.Submit(ctx, foreign, Input{RequestID: "foreign", Kind: "message", Content: "hello", Options: coreOptions("echo")})
			return err
		}},
		{"check idle", func() error { return a.CheckIdle(ctx, foreign) }},
		{"reset", func() error { return a.Reset(ctx, foreign, "foreign-reset", "") }},
		{"continue", func() error {
			_, err := a.Continue(ctx, foreign, "foreign-continue", Input{Options: coreOptions("echo")})
			return err
		}},
		{"compact", func() error {
			return a.Compact(ctx, foreign, "keep", "foreign-compact", Input{Model: ModelRef{Provider: "faux", ModelID: "echo"}})
		}},
		{"fork", func() error { _, _, err := a.Fork(ctx, foreign, 0, false, nil); return err }},
		{"stop", func() error { return a.StopSession(ctx, foreign) }},
		{"watch", func() error {
			w, err := a.Watch(ctx, foreign)
			if err == nil {
				w.Close()
			}
			return err
		}},
	}
	for _, check := range checks {
		if err := check.call(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s with foreign Ref error = %v, want ErrNotFound", check.name, err)
		}
	}
	after, err := a.History(ctx, ref, 1<<60, 100)
	if err != nil || len(after.Items) != len(before.Items) {
		t.Fatalf("history changed by foreign calls: before=%d after=%d err=%v", len(before.Items), len(after.Items), err)
	}
	if _, err := os.Stat(filepath.Join(a.config.DataDir, "agents", "beta")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("foreign Ref opened beta resources: %v", err)
	}
	mu.Lock()
	if opens["beta"] != 0 {
		mu.Unlock()
		t.Fatalf("foreign Ref opened beta resources %d times", opens["beta"])
	}
	mu.Unlock()
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	b := coreEngine(t, config)
	outcome, err := b.RecoveryOutcome(ctx, foreign, "done")
	if err != nil || outcome.State != RecoveryAbsent {
		t.Fatalf("foreign recovery = %+v, %v", outcome, err)
	}
	owner, err := b.RecoveryOutcome(ctx, ref, "done")
	if err != nil || owner.State != RecoverySettled || owner.Outcome.Answer != "echo: hello" {
		t.Fatalf("owner recovery = %+v, %v", owner, err)
	}
}

func TestUserConcurrentBotsKeepToolsAndModelsIsolated(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	go func() {
		got := 0
		for got < 2 {
			select {
			case <-started:
				got++
			case <-ctx.Done():
				close(release)
				return
			}
		}
		close(release)
	}()
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), Extensions: func(_ context.Context, rt ExtensionRuntime) ExtensionSet {
		bot := rt.BotID
		tool := NewContextTextTool("shared_tool", "Resolve the calling Bot.", ObjectSchema(nil, map[string]any{}), true,
			func(ctx context.Context, call TaskContext, _ struct{}) (string, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-release:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				return bot + "|" + call.BotID + "|" + strconv.FormatInt(call.ConversationID, 10), nil
			})
		return ExtensionSet{Before: map[string][]*Extension{"vault": {{Name: "shared-tool", Tools: []*durable.ToolRegistration{tool.Native(bot)}}}}}
	}}
	a := coreEngine(t, config)
	alpha := coreCreate(t, a, "alpha", coreOptions("tool"))
	beta := coreCreate(t, a, "beta", coreOptions("direct-content"))
	var wg sync.WaitGroup
	var alphaOut, betaOut Outcome
	var alphaErr, betaErr error
	wg.Go(func() {
		sub, err := a.Submit(ctx, alpha, Input{RequestID: "shared", Kind: "message", Origin: "web", Content: "shared_tool {}", Options: coreOptions("tool")})
		if err == nil {
			alphaOut, alphaErr = sub.Wait(ctx)
		} else {
			alphaErr = err
		}
	})
	wg.Go(func() {
		sub, err := a.Submit(ctx, beta, Input{RequestID: "shared", Kind: "message", Origin: "web", Content: "shared_tool {}", Options: coreOptions("direct-content")})
		if err == nil {
			betaOut, betaErr = sub.Wait(ctx)
		} else {
			betaErr = err
		}
	})
	wg.Wait()
	if alphaErr != nil || betaErr != nil {
		t.Fatalf("concurrent work: alpha=%v beta=%v", alphaErr, betaErr)
	}
	wantAlpha := "tool: alpha|alpha|" + strconv.FormatInt(alpha.ID, 10)
	if alphaOut.Status != "done" || alphaOut.Answer != wantAlpha {
		t.Fatalf("alpha outcome = %+v, want %q", alphaOut, wantAlpha)
	}
	wantBeta := "beta|beta|" + strconv.FormatInt(beta.ID, 10)
	if betaOut.Status != "done" || !strings.HasPrefix(betaOut.Answer, "tool: ") || !strings.Contains(betaOut.Answer, wantBeta) ||
		strings.Contains(betaOut.Answer, "alpha|") || !strings.Contains(betaOut.Answer, `"text"`) {
		t.Fatalf("beta outcome = %+v, want direct-content with %q", betaOut, wantBeta)
	}
	a.sharedMu.Lock()
	beforeHarness, beforeStore := a.sharedHarness, a.store
	a.sharedMu.Unlock()
	_, again, err := a.ensureShared(ctx)
	if err != nil || again != beforeHarness {
		t.Fatalf("ensureShared changed Harness: %v", err)
	}
	if err := a.Reload(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	a.sharedMu.Lock()
	afterHarness, afterStore := a.sharedHarness, a.store
	a.sharedMu.Unlock()
	if afterHarness != beforeHarness || afterStore != beforeStore {
		t.Fatal("reload replaced the shared Harness or store")
	}
}

func TestUserDeletingAndReloadingOneBotKeepsAnotherWorking(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	data := t.TempDir()
	conn := testControlDB(t, data)
	seedEngineBot(t, conn, "alpha")
	seedEngineBot(t, conn, "beta")
	a := coreEngine(t, Config{DataDir: data, Home: t.TempDir(), ControlDB: conn})
	alpha := coreCreate(t, a, "alpha", coreOptions("echo"))
	beta := coreCreate(t, a, "beta", coreOptions("bash"))
	gate, started := filepath.Join(t.TempDir(), "gate"), filepath.Join(t.TempDir(), "started")
	t.Cleanup(func() { _ = os.WriteFile(gate, nil, 0o600) })
	command := fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.05; done; echo released", started, gate)
	busy := coreSubmit(t, a, beta, "busy", command, "bash")
	coreFile(t, started)
	if err := a.Reload(ctx, "alpha"); err != nil {
		t.Fatalf("hot reload alpha while beta works: %v", err)
	}
	lease, err := a.ReserveDelete(ctx, "alpha")
	if err != nil {
		t.Fatalf("reserve alpha delete while beta works: %v", err)
	}
	defer lease.Abort()
	if err := lease.CommitClose(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := datadb.DeleteBotData(ctx, tx, datadb.DeleteBotOptions{BotID: "alpha", Now: time.Now()})
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	a.ForgetConversations(deleted.BotID, deleted.ConversationIDs)
	if _, err := a.History(ctx, alpha, 1<<60, 100); !errors.Is(err, ErrItemNotFound) && !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted alpha history error = %v", err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, busy); got.Status != "done" || got.Answer != "bash: released" {
		t.Fatalf("beta work during alpha delete/reload = %+v", got)
	}
	if got := coreWait(t, coreSubmit(t, a, beta, "after", "still here", "echo")); got.Answer != "echo: still here" {
		t.Fatalf("beta work after alpha delete = %+v", got)
	}
}

func TestUserColdHistoryDuringOtherBotConversion(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a := coreEngine(t, Config{})
	ref := coreCreate(t, a, "reader", coreOptions("echo"))
	other := coreCreate(t, a, "other", coreOptions("echo"))
	// Given a cold reader waiting for the only control connection.
	a.ForgetConversations("", []int64{ref.ID})
	a.control.SetMaxOpenConns(1)
	conn, err := a.control.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := a.control.Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		_, err := a.History(ctx, ref, 100, 10)
		done <- err
	}()
	for a.control.Stats().WaitCount == waits {
		select {
		case err := <-done:
			t.Fatalf("read finished before control lookup: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	// When another Bot transfers its conversation during the lookup.
	if _, err := conn.ExecContext(ctx, "UPDATE conversation_owners SET bot_id='coordinator' WHERE conversation_id=?", other.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.RefreshConverted(ctx, other.BotID, []int64{other.ID}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	// Then the reader still has access and only the new owner sees the transfer.
	if err := <-done; err != nil {
		t.Fatalf("unrelated history rejected: %v", err)
	}
	if _, err := a.History(ctx, other, 100, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("former owner: %v", err)
	}
	if _, err := a.History(ctx, Ref{BotID: "coordinator", ID: other.ID}, 100, 10); err != nil {
		t.Fatalf("new owner: %v", err)
	}
}
