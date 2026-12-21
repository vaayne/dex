package engine

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/dexoar"
)

func TestEngineDexOARModelsQuotaSetupAndPrompt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "dexoar-helper.mjs")
	src := `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
let seenOpen = null;
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      if (p.runtimeId) {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: [{
            runtimeId: p.runtimeId,
            installation: { kind: "available", version: "1.0", command: "/bin/demo" },
            capabilities: { images: true, mcpTransports: ["stdio"] },
          }],
        });
      } else {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: [
            { runtimeId: "codex", installation: { kind: "available", version: "1.0", command: "/bin/codex" } },
            { runtimeId: "opencode", installation: { kind: "not_found" } },
          ],
        });
      }
      break;
    case "runtime.accountStatus":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: "codex", status: { kind: "logged_out" } }] });
      break;
    case "runtime.models":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          runtimeId: p.runtimeId,
          models: {
            kind: "ok",
            models: [
              { id: "other" },
              { id: "m", default: true, displayName: "Model", effortLevels: ["off", "high"] },
              { id: "old", disabled: { reason: "gone" } },
            ],
          },
        },
      });
      break;
    case "runtime.accountUsage":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          runtimeId: p.runtimeId,
          accountUsage: {
            kind: "available",
            plan: "Pro",
            rateLimited: false,
            windows: [{ label: "Daily", durationMs: 86400000, usedRatio: 0.5, resetsAt: "2026-01-01T00:00:00Z" }],
          },
        },
      });
      break;
    case "runtime.install":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { runtimeId: p.runtimeId, result: { kind: p.runtimeId === "opencode" && p.line === "v2" ? "installed" : "failed" } },
      });
      break;
    case "runtime.login":
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "auth_url", url: "javascript:bad" } } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "auth_url", url: "https://example.test/auth" } } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: p.handleId, event: { kind: "login_event", event: { kind: "device_code", verificationUri: "https://example.test/dev", userCode: "A1-B2" } } } });
      send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: p.runtimeId, result: { kind: p.runtimeId === "claude" ? "manual" : "logged_in" } } });
      break;
    case "runtime.login.cancel":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
    case "session.open":
      seenOpen = p;
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: "dex-oar-sess-1",
          runtimeId: p.runtimeId,
          capabilities: {
            session: { queue: { durable: false }, attribution: "none", images: true },
            methods: { steer: true, withdraw: true, compact: true, configure: true, stopTask: true },
          },
        },
      });
      break;
    case "session.input": {
      const ok = seenOpen && Array.isArray(seenOpen.mcpServers) && seenOpen.mcpServers.length === 1 && Array.isArray(p.images) && p.images.length === 1;
      send({ jsonrpc: "2.0", id: req.id, result: ok ? { kind: "accepted", seq: 1 } : { kind: "rejected", reason: "missing mcpServers or images" } });
      if (ok) {
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "dex-oar-sess-1", event: { kind: "reasoning", content: { kind: "text", text: "hmm" } } } });
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "dex-oar-sess-1", event: { kind: "text_delta", text: "hello from dex-oar" } } });
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "dex-oar-sess-1", event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      }
      break;
    }
    case "session.close":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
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
		OpenUpload: func(string, string) (io.ReadCloser, Attachment, error) {
			return io.NopCloser(strings.NewReader("png-bytes")), Attachment{MimeType: "image/png"}, nil
		},
	})
	a.Catalog.dexoarCfg = dexoar.Config{ScriptPath: script}

	p := ProviderSettings{ID: "dexoar-demo", API: "oar", Command: dexOARCommand, Args: "demo"}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}

	models, err := a.Catalog.ListProviderModels(t.Context(), p)
	if err != nil || len(models) != 2 || models[0].ID != "m" || !models[0].SupportsImages || !models[0].Reasoning {
		t.Fatalf("models = (%+v, %v)", models, err)
	}
	quota, err := a.Catalog.CLIQuota(t.Context(), p.ID)
	if err != nil || !quota.Supported || quota.Plan != "Pro" || len(quota.Windows) != 1 || quota.Windows[0].UsedPercent != 50 {
		t.Fatalf("quota = (%+v, %v)", quota, err)
	}

	runtimes, err := a.Catalog.dexOARRuntimes(t.Context(), "local")
	if err != nil {
		t.Fatalf("dexOARRuntimes: %v", err)
	}
	wantRT := OARRuntime{ID: "codex", Installation: "available", Version: "1.0", Command: "/bin/codex", Status: "logged_out"}
	if !slices.Contains(runtimes, wantRT) {
		t.Fatalf("runtimes = %+v, missing %+v", runtimes, wantRT)
	}

	var events []OAREvent
	emit := func(ev OAREvent) error {
		events = append(events, ev)
		return nil
	}
	if err := a.Catalog.setupDexOAR(t.Context(), "local", "install", "opencode", "v2", emit); err != nil {
		t.Fatalf("setup install: %v", err)
	}
	if err := a.Catalog.setupDexOAR(t.Context(), "local", "login", "codex", "", emit); err != nil {
		t.Fatalf("setup login: %v", err)
	}
	wantEvents := []OAREvent{
		{Kind: "auth_url", URL: "https://example.test/auth"},
		{Kind: "device_code", URL: "https://example.test/dev", Code: "A1-B2"},
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("login events = %+v, want %+v", events, wantEvents)
	}

	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = dexOARCommand, "demo"
	b.bridge = &cliBridge{command: "dex", url: "http://example.invalid", token: "secret-token", routing: "bridge enabled"}
	var gotText, gotThinking strings.Builder
	answer, failure := a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{
			Target:      &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}, ThinkingLevel: "high", Instructions: "inst"},
			EntryKind:   "dex.user",
			Text:        "hello\n\nAttached files:\n- /pic.png",
			Attachments: []Attachment{{ID: "img1", MimeType: "image/png", Name: "pic.png", Path: "/pic.png"}},
		},
	}, CLIStream{
		OnText:     func(s string) { gotText.WriteString(s) },
		OnThinking: func(s string) { gotThinking.WriteString(s) },
	}, fixtureCLIHooks(&b))
	if failure != "" {
		t.Fatalf("PromptCLI failure = %q", failure)
	}
	if answer != "hello from dex-oar" || gotText.String() != "hello from dex-oar" || gotThinking.String() != "hmm" {
		t.Fatalf("answer=%q text=%q thinking=%q", answer, gotText.String(), gotThinking.String())
	}
	if b.ExternalID != "dex-oar-sess-1" {
		t.Fatalf("ExternalID = %q, want dex-oar-sess-1", b.ExternalID)
	}
}

func TestEngineDexOARResetsSessionOnResumeRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "resume-helper.mjs")
	src := `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available" }, capabilities: {} }] });
      break;
    case "session.open":
      if (p.resume === "stale-id") {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "missing session", data: { name: "SessionNotFoundError" } } });
        return;
      }
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: {
          handleId: p.handleId,
          sessionId: "fresh-id",
          runtimeId: p.runtimeId,
          capabilities: { session: { queue: { durable: false } }, methods: {} },
        },
      });
      break;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1 } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "fresh-id", event: { kind: "text_delta", text: "recovered" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "fresh-id", event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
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
	a.Catalog.dexoarCfg = dexoar.Config{ScriptPath: script}
	p := ProviderSettings{ID: "dexoar-resume", API: "oar", Command: dexOARCommand, Args: "demo", Models: []string{"m"}}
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
	b.Command, b.Runtime, b.ExternalID = dexOARCommand, "demo", "stale-id"
	answer, failure := a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{Target: &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}, EntryKind: "dex.user", Text: "hi"},
	}, CLIStream{}, fixtureCLIHooks(&b))
	if failure != "" || answer != "recovered" || b.ExternalID != "fresh-id" {
		t.Fatalf("got answer=%q failure=%q externalID=%q", answer, failure, b.ExternalID)
	}
}
