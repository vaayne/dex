package session

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserCLIUsageUpdatesAreDeduplicatedThrottledAndFlushed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `
		CREATE TABLE usage_writes (id INTEGER PRIMARY KEY AUTOINCREMENT, usage_json TEXT NOT NULL);
		CREATE TRIGGER track_cli_usage_writes AFTER UPDATE OF usage_json ON cli_bindings
		BEGIN
			INSERT INTO usage_writes (usage_json) VALUES (NEW.usage_json);
		END;
	`); err != nil {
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

	script := filepath.Join(dir, "usage-helper.mjs")
	src := `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let activeHandle = null;
let activeSession = null;
let seq = 0;
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: [{ runtimeId: p.runtimeId, installation: { kind: "available", version: "1.0" }, capabilities: {} }],
      });
      break;
    case "session.open":
      activeHandle = p.handleId;
      activeSession = p.resume || "sess-1";
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { handleId: p.handleId, sessionId: activeSession, runtimeId: p.runtimeId, capabilities: { session: { queue: { durable: false } }, methods: {} } },
      });
      break;
    case "session.input":
      seq++;
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq } });
      const emitUsage = (tokens) => send({
        jsonrpc: "2.0",
        method: "session.event",
        params: {
          handleId: p.handleId,
          sessionId: activeSession,
          event: { kind: "usage", usage: { context: { tokens, contextWindow: 100000 } } },
        },
      });
      emitUsage(100);
      emitUsage(100);
      emitUsage(200);
      emitUsage(300);
      emitUsage(400);
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "text_delta", text: "ok" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: activeSession, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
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
	bots.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH")},
	})
	if err := q.UpsertProvider(t.Context(), sqlc.UpsertProviderParams{
		ID: "dexoar-usage", Name: "usage", Api: "oar", Command: "dex-oar", Args: "usage", RunnerID: runner.LocalID,
		Models: `["m"]`, ModelConfigs: `{}`, CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	op, err := bots.Catalog.ConfigureAsync(t.Context(), []engine.ProviderSettings{
		{ID: "dexoar-usage", API: "oar", Command: "dex-oar", Args: "usage", Models: []string{"m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}
	if err := q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{
		ID: "bot", Name: "Bot", ModelProvider: "dexoar-usage", ModelID: "m", ThinkingLevel: "off",
	}); err != nil {
		t.Fatal(err)
	}

	sess, err := service.Create(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	reqID := uuid.NewV7().String()
	if _, err := service.Send(t.Context(), "bot", sess.ChannelKey, Message{ID: reqID, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		sub, err := q.GetSubmission(t.Context(), reqID)
		if err == nil && sub.Status == "done" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	var writes []string
	rows, err := conn.QueryContext(t.Context(), `SELECT usage_json FROM usage_writes ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		writes = append(writes, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 {
		t.Fatalf("usage writes = %d (%v), want 2 (first immediate + final flush)", len(writes), writes)
	}
	var last engine.CLIUsage
	if err := json.Unmarshal([]byte(writes[len(writes)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if last.Used != 400 || last.Size != 100000 {
		t.Fatalf("final usage = %+v, want {Used:400 Size:100000}", last)
	}
}
