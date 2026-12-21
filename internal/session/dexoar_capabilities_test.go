package session

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dexoar"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

func TestUserDexOARLivePhaseStopTaskInspectForkAndMultiQueue(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	if err := q.CreateBotIfMissing(t.Context(), sqlc.CreateBotIfMissingParams{ID: "bot", Name: "Bot"}); err != nil {
		t.Fatal(err)
	}
	var service *Service
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dir, Queries: q})
	bots, err := engine.New(engine.Config{
		DataDir:    dir,
		MCPServers: engine.NewMCPStore(conn),
		Vault:      vaulttest.Open(t, conn, dir),
		Home:       t.TempDir(),
		BaseEnv:    map[string]string{"PATH": os.Getenv("PATH")},
		FakeModel:  true,
		ExecEnv:    mgr,
		CLITurn: func(ctx context.Context, req engine.CLIRequest, stream engine.CLIStream) (string, string) {
			return service.RunCLITurn(ctx, req, stream)
		},
		SessionRunner: func(ctx context.Context, ref engine.Ref) (string, error) {
			return service.SessionRunner(ctx, ref)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service = New(conn, bots, time.Now, nil, nil)
	bindTestChannelPolicy(service)
	t.Cleanup(sync.OnceFunc(func() {
		service.cancel()
		service.wg.Wait()
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = bots.Close(closeCtx)
		_ = conn.Close()
	}))
	r := &nativeTest{service: service, bots: bots, conn: conn, q: q, dir: dir}
	script := filepath.Join(dir, "cap-helper.mjs")
	src := `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let activeHandle = null;
let activeSession = null;
let seq = 0;
let forkCount = 0;
let stoppedTasks = [];
let seenForks = [];
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{
          runtimeId: p.runtimeId,
          installation: { kind: "available", version: "1.0" },
          capabilities: {
            steer: true,
            stopTask: true,
            manualCompaction: { kind: "supported", activeTurn: "reject" },
            refusedSessionOptions: p.runtimeId === "nofork" ? { fork: "unsupported" } : {},
          },
        }],
      });
      break;
    case "session.open":
      if (p.fork) {
        forkCount++;
        seenForks.push({ resume: p.resume, through: p.fork.through ?? "" });
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            handleId: p.handleId,
            sessionId: "forked-" + forkCount,
            runtimeId: p.runtimeId,
            capabilities: { session: { queue: { durable: false } }, methods: { stopTask: true } },
          },
        });
        return;
      }
      activeHandle = p.handleId;
      activeSession = p.resume || "sess-1";
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: activeSession,
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false } },
            methods: { steer: true, stopTask: true, contextBreakdown: true, resources: true, compact: true },
          },
        },
      });
      break;
    case "session.input":
      seq++;
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq } });
      if (p.text.includes("HOLD_TASK")) {
        send({
          jsonrpc: "2.0",
          method: "session.event",
          params: {
            handleId: p.handleId,
            sessionId: activeSession,
            event: { kind: "task_started", taskId: "task-99", taskType: "shell", description: "run suite", background: true },
          },
        });
        send({
          jsonrpc: "2.0",
          method: "session.event",
          params: {
            handleId: p.handleId,
            sessionId: activeSession,
            event: { kind: "tool_call_started", callId: "c1", tool: "mcp__dex__search" },
          },
        });
        return;
      }
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "text_delta", text: "done:" + p.text } },
      });
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "turn_ended", outcome: { kind: "completed" }, forkAnchor: "anchor-" + seq } },
      });
      break;
    case "session.stopTask":
      stoppedTasks.push(p.taskId);
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: ++seq } });
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "task_ended", taskId: p.taskId, status: "stopped" } },
      });
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "text_delta", text: "after-stop" } },
      });
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "turn_ended", outcome: { kind: "completed" }, forkAnchor: "anchor-after-stop" } },
      });
      break;
    case "session.status":
      send({ jsonrpc: "2.0", id: req.id, result: { seq, value: { kind: "running", phase: { tool: "bash", callId: "c1" }, lastEventAt: 100 } } });
      break;
    case "session.contextBreakdown":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { tokens: 2048, contextWindow: 100000, categories: [{ name: "System prompt", tokens: 2048, kind: "used" }] },
      });
      break;
    case "session.resources":
      send({ jsonrpc: "2.0", id: req.id, result: { scope: "shared_process", rss: 50000000, processes: 2 } });
      break;
    case "session.close":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	r.bots.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH")},
	})
	providers := []engine.ProviderSettings{
		{ID: "dexoar-cap", API: "oar", Command: "dex-oar", Args: "full", Models: []string{"m"}},
		{ID: "dexoar-nofork", API: "oar", Command: "dex-oar", Args: "nofork", Models: []string{"m"}},
	}
	for _, p := range providers {
		if err := r.q.UpsertProvider(t.Context(), sqlc.UpsertProviderParams{
			ID: p.ID, Name: p.ID, Api: p.API, Command: p.Command, Args: p.Args, RunnerID: runner.LocalID,
			Models: `["m"]`, ModelConfigs: `{}`, CreatedAt: time.Now().UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	op, err := r.bots.Catalog.ConfigureAsync(t.Context(), providers)
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}
	if err := r.q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{
		ID: "bot", Name: "Bot", ModelProvider: "dexoar-cap", ModelID: "m", ThinkingLevel: "off",
	}); err != nil {
		t.Fatal(err)
	}

	sess, err := r.service.Create(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}

	// Verify dexoar-nofork refuses fork and populates CachedOARCapabilities with Fork=false.
	if _, err := r.bots.ForkDexOAR(t.Context(), engine.CLIBinding{
		Command: "dex-oar", Runtime: "nofork", RunnerID: runner.LocalID, Cwd: dir, ExternalID: "ext-1",
	}, "dexoar-nofork", ""); err == nil {
		t.Fatal("expected dexoar-nofork ForkDexOAR to fail")
	}
	if caps, ok := r.bots.Catalog.CachedOARCapabilities("dexoar-nofork"); !ok || caps.Fork {
		t.Fatalf("dexoar-nofork caps = (%+v, %v), want Fork=false", caps, ok)
	}

	var wg sync.WaitGroup
	firstDone := make(chan error, 1)
	wg.Go(func() {
		_, err := r.service.Send(t.Context(), "bot", sess.ChannelKey, Message{ID: uuid.NewV7().String(), Content: "HOLD_TASK"})
		firstDone <- err
	})

	// Wait until the active task and tool phase appear.
	var ref engine.Ref
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := r.service.Get(t.Context(), "bot", sess.ID)
		if err == nil && cur.ExecutionID != 0 {
			ref = engine.Ref{BotID: "bot", ID: cur.ExecutionID}
			if live := r.bots.CLILiveState(ref); live != nil && live.Running && len(live.Tasks) == 1 && live.Tool == "search" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	live := r.bots.CLILiveState(ref)
	if live == nil || !live.Running || len(live.Tasks) != 1 || live.Tasks[0].ID != "task-99" || !live.CanStopTask || live.Tool != "search" {
		t.Fatalf("unexpected live state: %+v", live)
	}
	if caps, ok := r.bots.Catalog.CachedOARCapabilities("dexoar-cap"); !ok || !caps.StopTask || !caps.Fork {
		t.Fatalf("dexoar-cap caps = (%+v, %v), want StopTask=true Fork=true", caps, ok)
	}

	// Queue two extra follow-up messages while the first turn is held open (one goes to PiG slot, one stays pending in DB).
	q1ID, q2ID := uuid.NewV7().String(), uuid.NewV7().String()
	go func() {
		_, _ = r.service.Send(context.WithoutCancel(t.Context()), "bot", sess.ChannelKey, Message{ID: q1ID, Content: "queued-1"})
	}()
	// Wait briefly so q1 occupies the PiG follow-up slot before q2 arrives.
	time.Sleep(150 * time.Millisecond)
	go func() {
		_, _ = r.service.Send(context.WithoutCancel(t.Context()), "bot", sess.ChannelKey, Message{ID: q2ID, Content: "queued-2"})
	}()

	var queued []engine.Item
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		queued, err = r.service.PendingQueuedUserItems(t.Context(), sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(queued, func(item engine.Item) bool { return item.ID == q2ID }) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !slices.ContainsFunc(queued, func(item engine.Item) bool { return item.ID == q2ID }) {
		t.Fatalf("expected pending DB-queued user item %s while CLI follow-up slot is occupied, got %+v", q2ID, queued)
	}

	// Withdraw q2ID while turn 1 still holds the CLI slot and verify PendingQueuedUserItems drops it.
	if _, err := r.service.Withdraw(t.Context(), "bot", sess.ID, q2ID); err != nil {
		t.Fatalf("Withdraw(q2ID): %v", err)
	}
	afterWithdraw, err := r.service.PendingQueuedUserItems(t.Context(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(afterWithdraw, func(item engine.Item) bool { return item.ID == q2ID }) {
		t.Fatalf("expected withdrawn item %s removed from PendingQueuedUserItems, got %+v", q2ID, afterWithdraw)
	}

	// Inspect runtime on demand (contextBreakdown + resources + status).
	info, err := r.service.CLIRuntime(t.Context(), "bot", sess.ID)
	if err != nil {
		t.Fatalf("CLIRuntime: %v", err)
	}
	if !info.Active || !info.Running || info.ContextBreakdown == nil || info.ContextBreakdown.Tokens != 2048 || info.Resources == nil || info.Resources.Processes != 2 {
		t.Fatalf("unexpected CLIRuntime: %+v", info)
	}

	// Stop the single background task, letting turn 1 finish.
	if err := r.service.StopCLITask(t.Context(), "bot", sess.ID, "task-99"); err != nil {
		t.Fatalf("StopCLITask: %v", err)
	}
	if err := <-firstDone; err != nil {
		t.Fatalf("first turn failed: %v", err)
	}

	// Wait for q1ID to settle.
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s1, err1 := r.q.GetSubmission(t.Context(), q1ID)
		if err1 == nil && s1.Status == "done" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	wg.Wait()

	// Verify native fork saved fork_anchor, created a native cli_binding on the forked session, and needs no handoff.
	forked, err := r.service.Fork(t.Context(), "bot", sess.ID, 0, false, uuid.NewV7().String(), "")
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	fb, err := r.q.GetCliBinding(t.Context(), forked.ID)
	if err != nil {
		t.Fatalf("forked cli_binding missing: %v", err)
	}
	if !fb.ExternalID.Valid || fb.ExternalID.String != "forked-1" {
		raw, _ := json.Marshal(fb)
		t.Fatalf("unexpected forked cli_binding: %s", raw)
	}
	if _, handoff := r.service.CLIDetails(t.Context(), forked, "bot"); handoff {
		t.Fatal("expected CLIDetails handoff=false after native fork")
	}
}
