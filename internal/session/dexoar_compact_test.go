package session

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dexoar"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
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
		{ID: "custom-oar", API: "oar", Command: "/usr/local/bin/custom-oar", Args: "supported", Models: []string{"m"}},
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

	// Custom external CLI provider always returns ErrCLICompact.
	setModel("custom-oar")
	bindSession(providers[0], "custom-ext")
	if err := r.service.Compact(t.Context(), "bot", main.ID, "keep", "req-custom"); !errors.Is(err, ErrCLICompact) {
		t.Fatalf("custom CLI compact err = %v, want ErrCLICompact", err)
	}

	// Unsupported dex-oar runtime returns ErrCLICompact.
	setModel("dexoar-unsup")
	bindSession(providers[1], "unsup-ext")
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

	// Supported dex-oar runtime with saved cli_binding compacts once and enforces idempotency.
	bindSession(providers[2], "sup-ext")
	if err := r.service.Compact(t.Context(), "bot", main.ID, "keep", "req-ok"); err != nil {
		t.Fatalf("supported compact err = %v", err)
	}
	if got := readCompacts(); got != 1 {
		t.Fatalf("compacts = %d, want 1", got)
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
	receipt, err := r.q.GetOperation(t.Context(), "req-ok")
	if err != nil || receipt.Action != actionCompact || receipt.SessionID != main.ID {
		t.Fatalf("operation receipt = (%+v, %v)", receipt, err)
	}
}
