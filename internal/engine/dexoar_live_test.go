package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/dexoar"
)

func TestEngineDexOARWarmReuseConfigureSteerAndWithdraw(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statsFile := filepath.Join(dir, "stats.json")
	script := filepath.Join(dir, "live-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = {
  opens: 0,
  configures: [],
  inputs: [],
  steers: [],
  withdraws: [],
  stopTasks: [],
  aborts: 0,
  closes: 0,
};
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let activeHandle = null;
let blockedTurn = false;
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
          capabilities: { images: true, mcpTransports: ["stdio"], steer: true, stopTask: true },
        }],
      });
      break;
    case "session.open":
      stats.opens++;
      save();
      activeHandle = p.handleId;
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: "warm-sess-" + stats.opens,
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false }, attribution: "none", images: true },
            methods: { steer: true, withdraw: true, compact: true, configure: true, stopTask: true },
          },
        },
      });
      break;
    case "session.configure":
      stats.configures.push({ model: p.model, effort: p.effort });
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      break;
    case "session.input":
      if (p.mode === "steer") {
        stats.steers.push({ text: p.text, inputId: p.inputId });
        save();
        send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 2 } });
        if (blockedTurn) {
          blockedTurn = false;
          send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "warm-sess-" + stats.opens, event: { kind: "text_delta", text: "steered:" + p.text } } });
          send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "warm-sess-" + stats.opens, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
        }
        return;
      }
      stats.inputs.push({ text: p.text });
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      if (p.text.includes("BLOCK_UNTIL_STEER")) {
        blockedTurn = true;
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "warm-sess-" + stats.opens, event: { kind: "text_delta", text: "waiting;" } } });
        return;
      }
      if (p.text.includes("BLOCK_FOR_CANCEL")) {
        blockedTurn = true;
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "warm-sess-" + stats.opens, event: { kind: "text_delta", text: "pending;" } } });
        return;
      }
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "warm-sess-" + stats.opens, event: { kind: "text_delta", text: "ok:" + stats.inputs.length } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "warm-sess-" + stats.opens, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    case "session.stopTask":
      stats.stopTasks.push(p.taskId);
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 4 } });
      break;
    case "session.abort":
      stats.aborts++;
      blockedTurn = false;
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 5 } });
      break;
    case "session.close":
      stats.closes++;
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	readStats := func() (s struct {
		Opens      int `json:"opens"`
		Configures []struct {
			Model  string `json:"model"`
			Effort string `json:"effort"`
		} `json:"configures"`
		Inputs []struct {
			Text string `json:"text"`
		} `json:"inputs"`
		Steers []struct {
			Text    string `json:"text"`
			InputID string `json:"inputId"`
		} `json:"steers"`
		StopTasks []string `json:"stopTasks"`
		Aborts    int      `json:"aborts"`
		Closes    int      `json:"closes"`
	}) {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	a := coreEngine(t, Config{
		CLITimeout: 15 * time.Second,
		BaseEnv:    map[string]string{"PATH": os.Getenv("PATH")},
	})
	a.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile},
	})

	p := ProviderSettings{ID: "dexoar-live", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m1", "m2"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "demo"
	ref := coreCreate(t, a, "bot", Options{CLI: true, Model: ModelRef{Provider: p.ID, ModelID: "m1"}})
	hooks := fixtureCLIHooks(&b)

	runTurn := func(ctx context.Context, model, effort, text string, stream CLIStream) (string, string) {
		return a.PromptCLI(ctx, b, CLIPrompt{
			Request: CLIRequest{
				Ref:       ref,
				Target:    &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: model}, ThinkingLevel: effort, Instructions: "same-inst"},
				EntryKind: "dex.user",
				Text:      text,
			},
		}, stream, hooks)
	}

	// Turn 1 opens handle.
	ans, fail := runTurn(t.Context(), "m1", "low", "turn-1", CLIStream{})
	if fail != "" || ans != "ok:1" || b.ExternalID != "warm-sess-1" {
		t.Fatalf("turn 1: ans=%q fail=%q ext=%q", ans, fail, b.ExternalID)
	}
	if s := readStats(); s.Opens != 1 || s.Closes != 0 {
		t.Fatalf("after turn 1 stats=%+v", s)
	}

	// Turn 2 reuses the warm handle.
	ans, fail = runTurn(t.Context(), "m1", "low", "turn-2", CLIStream{})
	if fail != "" || ans != "ok:2" {
		t.Fatalf("turn 2: ans=%q fail=%q", ans, fail)
	}
	if s := readStats(); s.Opens != 1 || len(s.Configures) != 0 {
		t.Fatalf("after turn 2 stats=%+v", s)
	}

	// Turn 3 reuses the warm handle and updates model+effort via session.configure.
	ans, fail = runTurn(t.Context(), "m2", "high", "turn-3", CLIStream{})
	if fail != "" || ans != "ok:3" {
		t.Fatalf("turn 3: ans=%q fail=%q", ans, fail)
	}
	if s := readStats(); s.Opens != 1 || len(s.Configures) != 1 || s.Configures[0].Model != "m2" || s.Configures[0].Effort != "high" {
		t.Fatalf("after turn 3 stats=%+v", s)
	}

	// Turn 4 blocks until mid-turn steer arrives; exercise withdraw and stopTask too.
	started := make(chan struct{}, 1)
	done := make(chan struct {
		ans, fail string
	}, 1)
	go func() {
		a4, f4 := runTurn(t.Context(), "m2", "high", "BLOCK_UNTIL_STEER", CLIStream{
			OnText: func(delta string) {
				if strings.Contains(delta, "waiting;") {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			},
		})
		done <- struct{ ans, fail string }{a4, f4}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("turn 4 did not start")
	}

	if out, err := a.StopDexOARTask(t.Context(), ref, "task-1"); err != nil || out.Kind != "accepted" {
		t.Fatalf("StopDexOARTask = (%+v, %v)", out, err)
	}
	if out, err := a.SteerDexOARInput(t.Context(), ref, Input{Content: "focus", RequestID: "steer-1", Model: ModelRef{Provider: p.ID, ModelID: "m2"}}); err != nil || out.Kind != "accepted" {
		t.Fatalf("SteerDexOARInput = (%+v, %v)", out, err)
	}

	res4 := <-done
	if res4.fail != "" || !strings.Contains(res4.ans, "steered:focus") {
		t.Fatalf("turn 4: %+v", res4)
	}
	if s := readStats(); s.Opens != 1 || len(s.Steers) != 1 || len(s.StopTasks) != 1 {
		t.Fatalf("after turn 4 stats=%+v", s)
	}

	// Turn 5 cancelled mid-turn must abort, close, and evict the warm handle.
	cancelCtx, cancel := context.WithCancel(t.Context())
	started5 := make(chan struct{}, 1)
	done5 := make(chan string, 1)
	go func() {
		_, f5 := runTurn(cancelCtx, "m2", "high", "BLOCK_FOR_CANCEL", CLIStream{
			OnText: func(delta string) {
				if strings.Contains(delta, "pending;") {
					select {
					case started5 <- struct{}{}:
					default:
					}
				}
			},
		})
		done5 <- f5
	}()
	select {
	case <-started5:
	case <-time.After(5 * time.Second):
		t.Fatal("turn 5 did not start")
	}
	cancel()
	if f5 := <-done5; f5 == "" {
		t.Fatal("turn 5 should fail on cancel")
	}
	if s := readStats(); s.Aborts != 1 || s.Closes != 1 {
		t.Fatalf("after cancel stats=%+v", s)
	}

	// Turn 6 opens a fresh session after eviction, then stays warm until Bots.Close.
	b.ExternalID = ""
	ans, fail = runTurn(t.Context(), "m2", "high", "turn-6", CLIStream{})
	if fail != "" || ans != "ok:6" || b.ExternalID != "warm-sess-2" {
		t.Fatalf("turn 6: ans=%q fail=%q ext=%q", ans, fail, b.ExternalID)
	}
	if s := readStats(); s.Opens != 2 || s.Closes != 1 {
		t.Fatalf("before Close stats=%+v", s)
	}

	closeCtx, closeCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer closeCancel()
	if err := a.Close(closeCtx); err != nil {
		t.Fatalf("Bots.Close: %v", err)
	}
	if s := readStats(); s.Closes != 2 {
		t.Fatalf("after Bots.Close stats=%+v, want closes=2", s)
	}
}

func TestEngineDexOARCompactGatedByCapability(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statsFile := filepath.Join(dir, "compact-stats.json")
	script := filepath.Join(dir, "compact-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = { opens: 0, compacts: [], closes: 0 };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      if (p.runtimeId === "unsupported") {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: [{
            runtimeId: p.runtimeId,
            installation: { kind: "available", version: "1.0" },
            capabilities: { manualCompaction: { kind: "unsupported", reason: "not supported" } },
          }],
        });
      } else {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: [{
            runtimeId: p.runtimeId,
            installation: { kind: "available", version: "1.0" },
            capabilities: { manualCompaction: { kind: "supported", activeTurn: "reject" } },
          }],
        });
      }
      break;
    case "session.open":
      stats.opens++;
      save();
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: p.resume || "compact-sess-1",
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false } },
            methods: { compact: p.runtimeId === "supported" },
          },
        },
      });
      break;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "compact-sess-1", event: { kind: "text_delta", text: "ready" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "compact-sess-1", event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    case "session.compact":
      stats.compacts.push(p.handleId);
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });
      break;
    case "session.close":
      stats.closes++;
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	readStats := func() (s struct {
		Opens    int      `json:"opens"`
		Compacts []string `json:"compacts"`
		Closes   int      `json:"closes"`
	}) {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	a := coreEngine(t, Config{
		CLITimeout: 15 * time.Second,
		BaseEnv:    map[string]string{"PATH": os.Getenv("PATH")},
	})
	a.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile},
	})

	pUnsupported := ProviderSettings{ID: "dexoar-unsup", API: "oar", Command: "dex-oar", Args: "unsupported", Models: []string{"m"}}
	pSupported := ProviderSettings{ID: "dexoar-sup", API: "oar", Command: "dex-oar", Args: "supported", Models: []string{"m"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{pUnsupported, pSupported})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command = "dex-oar"

	// Unsupported runtime is rejected before any session.open or session.compact RPC.
	refWarm := coreCreate(t, a, "bot", Options{CLI: true, Model: ModelRef{Provider: pSupported.ID, ModelID: "m"}})
	refCold := coreCreate(t, a, "bot", Options{CLI: true, Model: ModelRef{Provider: pSupported.ID, ModelID: "m"}})
	b.Runtime, b.ExternalID = "unsupported", "sess-u"
	if _, err := a.CompactDexOAR(t.Context(), refWarm, b, pUnsupported.ID); !errors.Is(err, ErrDexOARUnsupportedControl) {
		t.Fatalf("unsupported compact err = %v, want ErrDexOARUnsupportedControl", err)
	}
	if s := readStats(); s.Opens != 0 || len(s.Compacts) != 0 {
		t.Fatalf("unsupported compact sent RPCs: %+v", s)
	}

	// Open a warm session via a completed turn, then compact on the warm handle.
	b.Runtime, b.ExternalID = "supported", ""
	ans, fail := a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{
			Ref:       refWarm,
			Target:    &CLITarget{Model: ModelRef{Provider: pSupported.ID, ModelID: "m"}},
			EntryKind: "dex.user",
			Text:      "hi",
		},
	}, CLIStream{}, fixtureCLIHooks(&b))
	if fail != "" || ans != "ready" || b.ExternalID != "compact-sess-1" {
		t.Fatalf("setup turn: ans=%q fail=%q ext=%q", ans, fail, b.ExternalID)
	}

	out, err := a.CompactDexOAR(t.Context(), refWarm, b, pSupported.ID)
	if err != nil || out.Kind != "completed" {
		t.Fatalf("warm compact = (%+v, %v)", out, err)
	}
	if s := readStats(); s.Opens != 1 || len(s.Compacts) != 1 || s.Closes != 0 {
		t.Fatalf("after warm compact stats=%+v", s)
	}

	// Cold compact resumes in a temporary handle and closes it.
	bCold := b
	bCold.ExternalID = "cold-sess-99"
	out, err = a.CompactDexOAR(t.Context(), refCold, bCold, pSupported.ID)
	if err != nil || out.Kind != "completed" {
		t.Fatalf("cold compact = (%+v, %v)", out, err)
	}
	if s := readStats(); s.Opens != 2 || len(s.Compacts) != 2 || s.Closes != 1 {
		t.Fatalf("after cold compact stats=%+v", s)
	}
}

func TestUserDexOARForeignRefRejectedBeforeExternalWork(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	statsFile := filepath.Join(dir, "foreign-ref-stats.json")
	script := filepath.Join(dir, "foreign-ref-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const statsFile = process.env.STATS_FILE;
const stats = { opens: 0, inputs: 0, compacts: [], closes: 0 };
const save = () => fs.writeFileSync(statsFile, JSON.stringify(stats));
save();
let lastSessionId = "foreign-sess-1";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      if (p.runtimeId === "unsupported") {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: [{
            runtimeId: p.runtimeId,
            installation: { kind: "available", version: "1.0" },
            capabilities: { manualCompaction: { kind: "unsupported", reason: "not supported" } },
          }],
        });
      } else {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: [{
            runtimeId: p.runtimeId,
            installation: { kind: "available", version: "1.0" },
            capabilities: { manualCompaction: { kind: "supported", activeTurn: "reject" } },
          }],
        });
      }
      break;
    case "session.open":
      stats.opens++;
      save();
      lastSessionId = p.resume || "foreign-sess-1";
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: lastSessionId,
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false } },
            methods: { compact: p.runtimeId === "supported" },
          },
        },
      });
      break;
    case "session.input":
      stats.inputs++;
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: lastSessionId, event: { kind: "text_delta", text: "ready" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: lastSessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    case "session.compact":
      stats.compacts.push(p.handleId);
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });
      break;
    case "session.close":
      stats.closes++;
      save();
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	readStats := func() (s struct {
		Opens    int      `json:"opens"`
		Inputs   int      `json:"inputs"`
		Compacts []string `json:"compacts"`
		Closes   int      `json:"closes"`
	}) {
		t.Helper()
		raw, err := os.ReadFile(statsFile)
		if errors.Is(err, os.ErrNotExist) {
			return s
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}})
	a.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH"), "STATS_FILE=" + statsFile},
	})
	p := ProviderSettings{ID: "dexoar-foreign-live", API: "oar", Command: "dex-oar", Args: "supported", Models: []string{"m"}}
	pUnsupported := ProviderSettings{ID: "dexoar-foreign-unsup", API: "oar", Command: "dex-oar", Args: "unsupported", Models: []string{"m"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p, pUnsupported})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "supported"
	target := &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}
	alphaRef := coreCreate(t, a, "alpha", Options{CLI: true, Model: target.Model})
	betaRef := coreCreate(t, a, "beta", Options{CLI: true, Model: target.Model})

	t.Run("PromptCLI", func(t *testing.T) {
		const wantFailure = "The session is not available for this Bot."
		badBinding := b
		badBinding.Cwd = filepath.Join(t.TempDir(), "missing-cwd")
		foreignRefs := []Ref{
			{BotID: "beta", ID: alphaRef.ID},
			{BotID: "alpha", ID: betaRef.ID},
			{BotID: "alpha", ID: -5},
			{BotID: "alpha", ID: 1 << 40},
		}
		before := readStats()
		loadCalls, revoked := 0, 0
		for _, ref := range foreignRefs {
			hooks := fixtureCLIHooks(&badBinding)
			prevRevoke := hooks.Revoke
			hooks.Revoke = func() {
				revoked++
				if prevRevoke != nil {
					prevRevoke()
				}
			}
			ans, failure := a.PromptCLI(t.Context(), badBinding, CLIPrompt{
				Request: CLIRequest{Ref: ref, Target: target, EntryKind: "dex.user", Text: "hi"},
				LoadHistory: func(context.Context) (CLIHistory, error) {
					loadCalls++
					return CLIHistory{}, nil
				},
			}, CLIStream{}, hooks)
			if ans != "" || failure != wantFailure {
				t.Errorf("PromptCLI(%+v) = (%q, %q), want (\"\", %q)", ref, ans, failure, wantFailure)
			}
		}
		if revoked != len(foreignRefs) {
			t.Errorf("Revoke calls = %d, want %d", revoked, len(foreignRefs))
		}
		if loadCalls != 0 {
			t.Errorf("LoadHistory called %d times on rejected refs", loadCalls)
		}
		if after := readStats(); after.Opens != before.Opens || after.Inputs != before.Inputs {
			t.Errorf("PromptCLI rejected refs started external work: before=%+v after=%+v", before, after)
		}
	})

	t.Run("CompactDexOAR", func(t *testing.T) {
		bUnsup := b
		bUnsup.Runtime, bUnsup.ExternalID = "unsupported", "unsup-external"
		bCold := b
		bCold.ExternalID = "beta-cold-external-secret"
		cases := []struct {
			ref      Ref
			binding  CLIBinding
			provider string
			wantErr  error
		}{
			{Ref{BotID: "alpha", ID: betaRef.ID}, bUnsup, pUnsupported.ID, ErrNotFound},
			{Ref{BotID: "beta", ID: alphaRef.ID}, bCold, p.ID, ErrNotFound},
			{Ref{BotID: "alpha", ID: -9}, bCold, p.ID, ErrInvalidInput},
			{Ref{BotID: "alpha", ID: 1 << 40}, bCold, p.ID, ErrNotFound},
		}
		before := readStats()
		for _, tc := range cases {
			_, err := a.CompactDexOAR(t.Context(), tc.ref, tc.binding, tc.provider)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("CompactDexOAR(%+v) err = %v, want %v", tc.ref, err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), bCold.ExternalID) {
				t.Errorf("CompactDexOAR(%+v) error leaked external session ID: %v", tc.ref, err)
			}
		}
		if after := readStats(); after.Opens != before.Opens || len(after.Compacts) != len(before.Compacts) {
			t.Errorf("CompactDexOAR rejected refs started external sessions: before=%+v after=%+v", before, after)
		}
	})

	t.Run("LegalPaths", func(t *testing.T) {
		// Zero ID remains valid for unassociated CLI prompts.
		ans, failure := a.PromptCLI(t.Context(), b, CLIPrompt{
			Request: CLIRequest{Ref: Ref{BotID: "alpha", ID: 0}, Target: target, EntryKind: "dex.user", Text: "hi"},
		}, CLIStream{}, fixtureCLIHooks(&b))
		if failure != "" || ans != "ready" {
			t.Fatalf("zero-ID PromptCLI = (%q, %q), want (\"ready\", \"\")", ans, failure)
		}

		// Zero ID remains valid for cold compact of an unlinked execution (session/run_actions.go).
		bZeroCold := b
		bZeroCold.ExternalID = "zero-id-cold-session"
		out, err := a.CompactDexOAR(t.Context(), Ref{BotID: "alpha", ID: 0}, bZeroCold, p.ID)
		if err != nil || out.Kind != "completed" {
			t.Fatalf("zero-ID cold CompactDexOAR = (%+v, %v)", out, err)
		}

		// Owner-matching non-zero ref remains valid on the cold path.
		bAlphaCold := b
		bAlphaCold.ExternalID = "alpha-owned-cold-session"
		out, err = a.CompactDexOAR(t.Context(), alphaRef, bAlphaCold, p.ID)
		if err != nil || out.Kind != "completed" {
			t.Fatalf("owner alpha cold CompactDexOAR = (%+v, %v)", out, err)
		}
		// Owner beta still reads its own history, untouched by rejected foreign calls.
		if _, err := a.History(t.Context(), betaRef, 1<<60, 100); err != nil {
			t.Fatalf("beta owner History: %v", err)
		}
	})
}

func TestEngineDexOARInspectAndFork(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "inspect-fork-helper.mjs")
	src := `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let lastFork = null;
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
            stopTask: true,
            refusedSessionOptions: p.runtimeId === "nofork" ? { fork: "not verified" } : {},
          },
        }],
      });
      break;
    case "session.open":
      if (p.fork) {
        lastFork = p.fork;
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            handleId: p.handleId,
            sessionId: "fork-copy-1",
            runtimeId: p.runtimeId,
            capabilities: { session: { queue: { durable: false } }, methods: {} },
          },
        });
        return;
      }
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: "src-1",
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false } },
            methods: { stopTask: true, contextBreakdown: true, resources: true },
          },
        },
      });
      break;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "src-1", event: { kind: "text_delta", text: "ok" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "src-1", event: { kind: "turn_ended", outcome: { kind: "completed" }, forkAnchor: "anc-1" } } });
      break;
    case "session.status":
      send({ jsonrpc: "2.0", id: req.id, result: { seq: 1, value: { kind: "idle" } } });
      break;
    case "session.contextBreakdown":
      send({ jsonrpc: "2.0", id: req.id, result: { tokens: 123, contextWindow: 10000, categories: [{ name: "Prompt", tokens: 123, kind: "used" }] } });
      break;
    case "session.resources":
      send({ jsonrpc: "2.0", id: req.id, result: { rss: 4096000, processes: 1 } });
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
	a := coreEngine(t, Config{
		CLITimeout: 15 * time.Second,
		BaseEnv:    map[string]string{"PATH": os.Getenv("PATH")},
	})
	a.Catalog.SetDexOARConfig(dexoar.Config{
		ScriptPath: script,
		Env:        []string{"PATH=" + os.Getenv("PATH")},
	})
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{
		{ID: "dexoar-ok", API: "oar", Command: "dex-oar", Args: "supported", Models: []string{"m"}},
		{ID: "dexoar-nofork", API: "oar", Command: "dex-oar", Args: "nofork", Models: []string{"m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "supported"
	opts := Options{CLI: true, Model: ModelRef{Provider: "dexoar-ok", ModelID: "m"}}
	ref := coreCreate(t, a, "bot", opts)
	var gotAnchor string
	hooks := fixtureCLIHooks(&b)
	hooks.OnForkAnchor = func(anchor string) { gotAnchor = anchor }
	ans, fail := a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{Ref: ref, Target: &CLITarget{Model: ModelRef{Provider: "dexoar-ok", ModelID: "m"}}, EntryKind: "dex.user", Text: "hi"},
	}, CLIStream{}, hooks)
	if fail != "" || ans != "ok" || gotAnchor != "anc-1" {
		t.Fatalf("ans=%q fail=%q anchor=%q", ans, fail, gotAnchor)
	}

	info, err := a.InspectDexOAR(t.Context(), ref)
	if err != nil {
		t.Fatalf("InspectDexOAR: %v", err)
	}
	if !info.Active || info.Running || !info.CanStopTask || !info.CanContextBreakdown || !info.CanResources || info.ContextBreakdown == nil || info.ContextBreakdown.Tokens != 123 || info.Resources == nil || info.Resources.Processes != 1 {
		t.Fatalf("unexpected info: %+v", info)
	}

	report, err := a.SessionContext(t.Context(), ref, opts, &CLIUsage{Used: 111, Size: 500})
	if err != nil || report.Estimated || report.Tokens != 123 || report.ContextWindow != 10000 ||
		len(report.Categories) != 1 || report.Categories[0].Name != "Prompt" ||
		report.Resources == nil || report.Resources.RSS != 4096000 || report.LatestTurn != nil {
		t.Fatalf("CLI runtime context: %+v, err: %v", report, err)
	}

	forkID, err := a.ForkDexOAR(t.Context(), b, "dexoar-ok", gotAnchor)
	if err != nil || forkID != "fork-copy-1" {
		t.Fatalf("ForkDexOAR = (%q, %v)", forkID, err)
	}

	if err := a.Reset(t.Context(), ref, "reset", ""); err != nil {
		t.Fatal(err)
	}
	report, err = a.SessionContext(t.Context(), ref, opts, nil)
	if err != nil || !report.Estimated || report.Tokens != 0 || report.Resources != nil {
		t.Errorf("CLI reset with old warm handle: %+v, err: %v", report, err)
	}

	bNoFork := b
	bNoFork.Runtime = "nofork"
	if _, err := a.ForkDexOAR(t.Context(), bNoFork, "dexoar-nofork", ""); !errors.Is(err, ErrDexOARUnsupportedControl) {
		t.Fatalf("nofork err = %v, want ErrDexOARUnsupportedControl", err)
	}
}
