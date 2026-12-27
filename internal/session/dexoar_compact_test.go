package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

func TestUserDexOARCompactGatedByCapability(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	dir := t.TempDir()
	statsFile := filepath.Join(dir, "session-compact-stats.json")
	script := filepath.Join(dir, "session-compact-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = { compacts: 0 };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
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
            manualCompaction: p.runtimeId === "supported"
              ? { kind: "supported", activeTurn: "reject" }
              : { kind: "unsupported", reason: "not supported" },
          },
        }],
      });
      break;
    case "session.open":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: p.resume || "s-1",
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false } },
            methods: { compact: p.runtimeId === "supported" },
          },
        },
      });
      break;
    case "session.compact":
      stats.compacts++;
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });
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
	readCompacts := func() int {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Compacts int `json:"compacts"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s.Compacts
	}

	r.bots.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile},
	})

	providers := []engine.ProviderSettings{
		{ID: "dexoar-unsup", API: "oar", Command: "dex-oar", Args: "unsupported", Models: []string{"m"}},
		{ID: "dexoar-sup", API: "oar", Command: "dex-oar", Args: "supported", Models: []string{"m"}},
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

	main, err := r.service.Main(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	setModel := func(providerID string) {
		t.Helper()
		if err := r.q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{
			ID: "bot", Name: "Bot", ModelProvider: providerID, ModelID: "m", ThinkingLevel: "off",
		}); err != nil {
			t.Fatal(err)
		}
	}
	cwd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	bindSession := func(p engine.ProviderSettings, extID string) {
		t.Helper()
		if err := r.q.DeleteCliBinding(t.Context(), main.ID); err != nil {
			t.Fatal(err)
		}
		if err := r.q.CreateCliBinding(t.Context(), sqlc.CreateCliBindingParams{
			SessionID: main.ID, ProviderID: p.ID, HostKey: "", RunnerID: runner.LocalID,
			Cwd: cwd, ModelID: "m", Command: p.Command, Runtime: p.Args,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.SetCliExternalID(t.Context(), sqlc.SetCliExternalIDParams{
			SessionID: main.ID, ExternalID: sql.NullString{String: extID, Valid: true},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Unsupported dex-oar runtime returns ErrCLICompact.
	setModel("dexoar-unsup")
	bindSession(providers[0], "unsup-ext")
	if err := r.service.Compact(t.Context(), "bot", main.ID, "keep", "req-unsup"); !errors.Is(err, ErrCLICompact) {
		t.Fatalf("unsupported compact err = %v, want ErrCLICompact", err)
	}

	// Supported dex-oar runtime without saved cli_binding returns ErrNothingToCompact.
	setModel("dexoar-sup")
	if err := r.q.DeleteCliBinding(t.Context(), main.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.service.Compact(t.Context(), "bot", main.ID, "keep", "req-unbound"); !errors.Is(err, ErrNothingToCompact) {
		t.Fatalf("unbound compact err = %v, want ErrNothingToCompact", err)
	}

	// Supported dex-oar runtime with saved cli_binding compacts once, records a
	// compaction boundary, clears cached usage, and enforces idempotency.
	ref, err := r.service.createExecution(t.Context(), main.ID, "bot", engine.Options{
		Model:       engine.ModelRef{Provider: "dexoar-sup", ModelID: "m"},
		CLI:         true,
		CLIRunnerID: runner.LocalID,
	})
	if err != nil {
		t.Fatal(err)
	}
	bindSession(providers[1], "sup-ext")
	if _, err := r.q.SetCliUsage(t.Context(), sqlc.SetCliUsageParams{
		SessionID: main.ID,
		UsageJson: `{"used":1200,"size":10000}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.Compact(t.Context(), "bot", main.ID, "keep", "req-ok"); err != nil {
		t.Fatalf("supported compact err = %v", err)
	}
	if got := readCompacts(); got != 1 {
		t.Fatalf("compacts = %d, want 1", got)
	}
	binding, err := r.q.GetCliBinding(t.Context(), main.ID)
	if err != nil {
		t.Fatal(err)
	}
	if binding.UsageJson != "" {
		t.Fatalf("usage_json = %q, want empty after compact", binding.UsageJson)
	}
	hist, err := r.bots.History(t.Context(), ref, 1<<30, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(hist.Items, func(it engine.Item) bool {
		return it.Kind == "boundary" && it.Boundary == "compaction" && it.Status == ""
	}) {
		t.Fatalf("expected compaction boundary in history, got %+v", hist.Items)
	}
	if err := r.service.Compact(t.Context(), "bot", main.ID, "keep", "req-ok"); err != nil {
		t.Fatalf("replay compact err = %v", err)
	}
	if got := readCompacts(); got != 1 {
		t.Fatalf("compacts after replay = %d, want 1", got)
	}
	if err := r.service.Compact(t.Context(), "bot", main.ID, "different", "req-ok"); !errors.Is(err, ErrOperationID) {
		t.Fatalf("conflicting replay err = %v, want ErrOperationID", err)
	}
	receipt, err := r.q.GetOperation(t.Context(), sqlc.GetOperationParams{UserID: "owner", Key: "req-ok"})
	if err != nil || receipt.Action != actionCompact || receipt.SessionID != main.ID {
		t.Fatalf("operation receipt = (%+v, %v)", receipt, err)
	}

	if caps, ok := r.bots.Catalog.CachedOARCapabilities("dexoar-unsup"); !ok || caps.Compact || caps.Steer || caps.CompactReason != "not supported" {
		t.Fatalf("CachedOARCapabilities(dexoar-unsup) = (%+v, %v), want ({false \"not supported\" false}, true)", caps, ok)
	}
	if caps, ok := r.bots.Catalog.CachedOARCapabilities("dexoar-sup"); !ok || !caps.Compact || caps.Steer || caps.CompactReason != "" {
		t.Fatalf("CachedOARCapabilities(dexoar-sup) = (%+v, %v), want ({true \"\" false}, true)", caps, ok)
	}
}

func TestUserDexOARSteer(t *testing.T) {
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

	statsFile := filepath.Join(dir, "steer-stats.json")
	startedFile := filepath.Join(dir, "turn-started")
	releaseFile := filepath.Join(dir, "turn-release")
	script := filepath.Join(dir, "steer-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const startedFile = process.env.STARTED_FILE;
const releaseFile = process.env.RELEASE_FILE;
const stats = { inputs: [] };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let active = null;
const sessions = new Map();
const finishTurn = (handleId, sessionId, reply) => {
  send({ jsonrpc: "2.0", method: "session.event", params: { handleId, sessionId, event: { kind: "text_delta", text: reply } } });
  send({ jsonrpc: "2.0", method: "session.event", params: { handleId, sessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
};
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
            steer: p.runtimeId === "steerable",
            manualCompaction: p.runtimeId === "steerable"
              ? { kind: "supported", activeTurn: "reject" }
              : { kind: "unsupported", reason: "no" },
          },
        }],
      });
      break;
    case "session.open": {
      const sid = p.resume || "s-" + p.runtimeId;
      sessions.set(p.handleId, sid);
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: sid,
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false } },
            methods: { steer: p.runtimeId === "steerable", compact: p.runtimeId === "steerable" },
          },
        },
      });
      break;
    }
    case "session.input": {
      stats.inputs.push({ mode: p.mode, text: p.text, inputId: p.inputId || "" });
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      if (p.mode === "steer") {
        if (active && active.handleId === p.handleId) {
          const cur = active;
          active = null;
          finishTurn(cur.handleId, cur.sessionId, "steered-done:" + p.text);
        }
        break;
      }
      if (p.text.includes("HOLD_TURN")) {
        active = { handleId: p.handleId, sessionId: "s-steerable" };
        fs.writeFileSync(startedFile, "1");
        const poll = setInterval(() => {
          if (!active) { clearInterval(poll); return; }
          if (fs.existsSync(releaseFile)) {
            const cur = active;
            active = null;
            clearInterval(poll);
            finishTurn(cur.handleId, cur.sessionId, "released");
          }
        }, 10);
      } else {
        finishTurn(p.handleId, sessions.get(p.handleId), "echo:" + p.text);
      }
      break;
    }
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
	readInputs := func() []struct {
		Mode    string `json:"mode"`
		Text    string `json:"text"`
		InputID string `json:"inputId"`
	} {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			return nil
		}
		var s struct {
			Inputs []struct {
				Mode    string `json:"mode"`
				Text    string `json:"text"`
				InputID string `json:"inputId"`
			} `json:"inputs"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil
		}
		return s.Inputs
	}

	bots.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			"STATS_FILE=" + statsFile,
			"STARTED_FILE=" + startedFile,
			"RELEASE_FILE=" + releaseFile,
		},
	})
	providers := []engine.ProviderSettings{
		{ID: "dexoar-steer", API: "oar", Command: "dex-oar", Args: "steerable", Models: []string{"m"}},
		{ID: "dexoar-plain", API: "oar", Command: "dex-oar", Args: "plain", Models: []string{"m"}},
	}
	for _, p := range providers {
		if err := q.UpsertProvider(t.Context(), sqlc.UpsertProviderParams{
			ID: p.ID, Name: p.ID, Api: p.API, Command: p.Command, Args: p.Args, RunnerID: runner.LocalID,
			Models: `["m"]`, ModelConfigs: `{}`, CreatedAt: time.Now().UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	op, err := bots.Catalog.ConfigureAsync(t.Context(), providers)
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	// 1. Steer while Turn #1 is active on a steer-capable dex-oar runtime.
	if err := q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{
		ID: "bot", Name: "Bot", ModelProvider: "dexoar-steer", ModelID: "m", ThinkingLevel: "off",
	}); err != nil {
		t.Fatal(err)
	}
	s1, err := service.Create(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	firstID := uuid.NewV7().String()
	if _, err := service.Send(t.Context(), "bot", s1.ChannelKey, Message{ID: firstID, Content: "HOLD_TURN"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	})
	steerID := uuid.NewV7().String()
	if _, err := service.Send(t.Context(), "bot", s1.ChannelKey, Message{ID: steerID, Content: "adjust course", WhenBusy: "steer"}); err != nil {
		t.Fatal(err)
	}
	if got := awaitReceipt(t, r, steerID); got.Status != "done" {
		t.Fatalf("steer status = %q (%s), want done", got.Status, got.Reason.String)
	}
	if got := awaitReceipt(t, r, firstID); got.Status != "done" {
		t.Fatalf("first turn status = %q (%s), want done", got.Status, got.Reason.String)
	}
	inputs := readInputs()
	if len(inputs) != 2 || inputs[0].Mode != "input" || inputs[1].Mode != "steer" || inputs[1].InputID != steerID {
		t.Fatalf("inputs = %+v, want [input, steer(%s)]", inputs, steerID)
	}
	s1After, err := service.Get(t.Context(), "bot", s1.ID)
	if err != nil {
		t.Fatal(err)
	}
	hist, err := bots.History(t.Context(), engine.Ref{BotID: "bot", ID: s1After.ExecutionID}, 1<<30, 50)
	if err != nil {
		t.Fatal(err)
	}
	userIdx := slices.IndexFunc(hist.Items, func(it engine.Item) bool { return it.Kind == "user" && it.Text == "adjust course" })
	assistantIdx := slices.IndexFunc(hist.Items, func(it engine.Item) bool { return it.Kind == "assistant" && it.Text == "steered-done:adjust course" })
	if userIdx < 0 || assistantIdx < 0 || userIdx > assistantIdx {
		t.Fatalf("expected steered user item before assistant reply, got userIdx=%d assistantIdx=%d items=%+v", userIdx, assistantIdx, hist.Items)
	}
	if caps, ok := bots.Catalog.CachedOARCapabilities("dexoar-steer"); !ok || !caps.Compact || !caps.Steer {
		t.Fatalf("CachedOARCapabilities(dexoar-steer) = (%+v, %v), want ({true true}, true)", caps, ok)
	}

	// 2. Steer on an idle / non-steerable dex-oar runtime falls back cleanly to followUp.
	if err := q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{
		ID: "bot", Name: "Bot", ModelProvider: "dexoar-plain", ModelID: "m", ThinkingLevel: "off",
	}); err != nil {
		t.Fatal(err)
	}
	s2, err := service.Create(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	fallbackID := uuid.NewV7().String()
	if _, err := service.Send(t.Context(), "bot", s2.ChannelKey, Message{ID: fallbackID, Content: "fallback hello", WhenBusy: "steer"}); err != nil {
		t.Fatal(err)
	}
	if got := awaitReceipt(t, r, fallbackID); got.Status != "done" {
		t.Fatalf("fallback status = %q (%s), want done", got.Status, got.Reason.String)
	}
	inputs = readInputs()
	if len(inputs) != 3 || inputs[2].Mode != "input" {
		t.Fatalf("inputs after fallback = %+v, want 3rd call mode=input", inputs)
	}
	if caps, ok := bots.Catalog.CachedOARCapabilities("dexoar-plain"); !ok || caps.Compact || caps.Steer {
		t.Fatalf("CachedOARCapabilities(dexoar-plain) = (%+v, %v), want ({false false}, true)", caps, ok)
	}
	// 3. Web steer waits behind a held independent request and answers separately.
	if err := os.Remove(startedFile); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{
		ID: "bot", Name: "Bot", ModelProvider: "dexoar-steer", ModelID: "m", ThinkingLevel: "off",
	}); err != nil {
		t.Fatal(err)
	}
	_, main := taskParent(t, r)
	if _, err := service.ToolSessionSend(t.Context(), main, SendArgs{ID: strconv.FormatInt(s1.ID, 10), Message: "HOLD_TURN"}); err != nil {
		t.Fatal(err)
	}
	request := turnID(main.Key)
	if err := service.admit(t.Context(), taskInput(t, r, request)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	})
	web := uuid.NewV7().String()
	if _, err := service.Send(t.Context(), "bot", s1.ChannelKey, Message{ID: web, Content: "private Web steer", WhenBusy: "steer"}); err != nil {
		t.Fatal(err)
	}
	if got := readInputs(); len(got) != 4 {
		t.Fatalf("Web steer entered the held independent CLI turn: %+v", got)
	}
	if err := os.WriteFile(releaseFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := awaitReceipt(t, r, request); got.Answer.String != "released" {
		t.Fatalf("independent answer contains the later Web input: %+v", got)
	}
	if !receipt(t, r, web).AdmittedAt.Valid {
		if err := service.admit(t.Context(), taskInput(t, r, web)); err != nil {
			t.Fatal(err)
		}
	}
	if got := awaitReceipt(t, r, web); got.Answer.String != "echo:private Web steer" {
		t.Fatalf("queued Web answer: %+v", got)
	}
	if got := readInputs(); len(got) != 5 || got[4].Mode != "input" || got[4].Text != "private Web steer" {
		t.Fatalf("wanted separate CLI input after release: %+v", got)
	}

}
