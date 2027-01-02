package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/dexoar"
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
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "dex-oar-sess-1", event: { kind: "usage", usage: { total: { input: 20, output: 3, cacheRead: 11, cacheWrite: 2 }, context: { tokens: 123, contextWindow: 1000 } } } } });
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

	p := ProviderSettings{ID: "dexoar-demo", API: "oar", Command: "dex-oar", Args: "demo"}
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

	runtimes, err := a.Catalog.OARRuntimes(t.Context(), "local")
	if err != nil {
		t.Fatalf("OARRuntimes: %v", err)
	}
	wantRT := OARRuntime{ID: "codex", Installation: "available", Version: "1.0", Command: "/bin/codex", Status: "logged_out"}
	if !slices.ContainsFunc(runtimes, func(row OARRuntime) bool { return reflect.DeepEqual(row, wantRT) }) {
		t.Fatalf("runtimes = %+v, missing %+v", runtimes, wantRT)
	}

	var events []OAREvent
	emit := func(ev OAREvent) error {
		events = append(events, ev)
		return nil
	}
	if err := a.Catalog.SetupOAR(t.Context(), "local", "install", "opencode", "v2", "", emit); err != nil {
		t.Fatalf("setup install: %v", err)
	}
	if err := a.Catalog.SetupOAR(t.Context(), "local", "login", "codex", "", "", emit); err != nil {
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
	b.Command, b.Runtime = "dex-oar", "demo"
	b.bridge = &cliBridge{command: "dex", url: "http://example.invalid", token: "secret-token", routing: "bridge enabled"}
	var gotText, gotThinking strings.Builder
	var gotUsage ai.Usage
	var gotContext CLIUsage
	hooks := fixtureCLIHooks(&b)
	hooks.OnContextUsage = func(usage CLIUsage) { gotContext = usage }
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
		OnUsage:    func(usage ai.Usage) { gotUsage = usage },
	}, hooks)
	if failure != "" {
		t.Fatalf("PromptCLI failure = %q", failure)
	}
	if answer != "hello from dex-oar" || gotText.String() != "hello from dex-oar" || gotThinking.String() != "hmm" {
		t.Fatalf("answer=%q text=%q thinking=%q", answer, gotText.String(), gotThinking.String())
	}
	if gotUsage.Input != 7 || gotUsage.Output != 3 || gotUsage.CacheRead != 11 || gotUsage.CacheWrite != 2 ||
		gotUsage.TotalTokens != 23 || gotContext != (CLIUsage{Used: 123, Size: 1000}) {
		t.Fatalf("OAR usage = %+v, context = %+v", gotUsage, gotContext)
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
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "fresh-id", event: { kind: "text_delta", text: p.text.includes("lazy handoff body") ? "recovered-with-handoff" : "recovered" } } });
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
	p := ProviderSettings{ID: "dexoar-resume", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m"}}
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
	b.Command, b.Runtime, b.ExternalID = "dex-oar", "demo", "stale-id"
	loadCalls := 0
	answer, failure := a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{Target: &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}, EntryKind: "dex.user", Text: "hi"},
		LoadHistory: func(context.Context) (CLIHistory, error) {
			loadCalls++
			return CLIHistory{view: durable.ContextView{
				Entries:       []durable.EntryRecord{{Kind: "dex.user"}},
				Contributions: [][]ai.Message{{ai.UserMessage{Content: ai.UserText("lazy handoff body")}}},
			}}, nil
		},
	}, CLIStream{}, fixtureCLIHooks(&b))
	if failure != "" || answer != "recovered-with-handoff" || b.ExternalID != "fresh-id" || loadCalls != 1 {
		t.Fatalf("got answer=%q failure=%q externalID=%q loadCalls=%d", answer, failure, b.ExternalID, loadCalls)
	}

	// Successful resume must not call LoadHistory.
	resumedLoads := 0
	answer, failure = a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{Target: &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}, EntryKind: "dex.user", Text: "hi again"},
		LoadHistory: func(context.Context) (CLIHistory, error) {
			resumedLoads++
			return CLIHistory{}, nil
		},
	}, CLIStream{}, fixtureCLIHooks(&b))
	if failure != "" || answer != "recovered" || resumedLoads != 0 {
		t.Fatalf("resume got answer=%q failure=%q resumedLoads=%d", answer, failure, resumedLoads)
	}
}

func TestOARHelpers(t *testing.T) {
	t.Parallel()

	// oarError redacts bridge URL/token, strips control chars, and bounds length.
	b := CLIBinding{bridge: &cliBridge{url: "http://example.invalid", token: "secret-tok"}}
	msg := oarError("OAR run failed", "boom\n"+strings.Repeat("x", 400)+" http://example.invalid secret-tok", b)
	if strings.Contains(msg, "example.invalid") || strings.Contains(msg, "secret-tok") || strings.ContainsAny(msg, "\r\n") || len(msg) > 360 {
		t.Fatalf("oarError did not sanitize: %q", msg)
	}

	// prepareOARPrompt handles refused appendSystemPrompt, slash commands, and system events.
	refusedCaps := oarCapabilities{dexoar.DeclaredCapabilities{
		RefusedSessionOptions: map[string]string{"appendSystemPrompt": "unsupported"},
	}}
	p := CLIPrompt{Request: CLIRequest{Target: &CLITarget{Instructions: "sys"}, EntryKind: "dex.user", Text: "hello"}}
	text, _, hash, fpHash := prepareOARPrompt(CLIBinding{}, p, refusedCaps, "")
	if !strings.Contains(text, "[Bot Instructions]") || hash == "" || fpHash != "" {
		t.Fatalf("refused instructions mismatch: text=%q hash=%q fpHash=%q", text, hash, fpHash)
	}
	slashP := CLIPrompt{Request: CLIRequest{Target: &CLITarget{Instructions: "sys"}, EntryKind: "dex.user", Text: "/status"}}
	slashText, _, slashHash, _ := prepareOARPrompt(CLIBinding{}, slashP, refusedCaps, "")
	if strings.Contains(slashText, "Bot Instructions") || slashHash != "" {
		t.Fatalf("slash command got inline instructions: text=%q hash=%q", slashText, slashHash)
	}
	wakeP := CLIPrompt{Request: CLIRequest{Target: &CLITarget{Instructions: "sys"}, EntryKind: "dex.wake", Text: "/monitor\nline2"}}
	wakeText, _, wakeHash, _ := prepareOARPrompt(CLIBinding{}, wakeP, refusedCaps, "")
	if !strings.Contains(wakeText, "[Bot Instructions]") || !strings.Contains(wakeText, "Current input:\n/monitor\nline2") || wakeHash == "" {
		t.Fatalf("wake event mismatch: text=%q hash=%q", wakeText, wakeHash)
	}

	// buildOARModels and parseOARQuota error/unsupported paths.
	if _, err := (&Catalog{}).buildOARModels(ProviderSettings{Args: "demo"}, oarCapabilities{}, &dexoar.ModelsResult{Kind: "unauthenticated"}, CLIBinding{}); err == nil || !strings.Contains(err.Error(), "Log in") {
		t.Fatalf("unauthenticated models err = %v", err)
	}
	if _, err := (&Catalog{}).buildOARModels(ProviderSettings{Args: "demo"}, oarCapabilities{}, &dexoar.ModelsResult{Kind: "ok"}, CLIBinding{}); err == nil {
		t.Fatal("empty models should fail")
	}
	if q, err := parseOARQuota(oarAccount{Kind: "unsupported"}, false); err != nil || q.Supported {
		t.Fatalf("unsupported quota = (%+v, %v)", q, err)
	}
	if _, err := parseOARQuota(oarAccount{Kind: "reauth_required"}, true); err == nil || !strings.Contains(err.Error(), "Runner") {
		t.Fatalf("remote reauth quota err = %v", err)
	}

	// bridgeMode chooses stdio, token-file, or http according to capabilities.
	stdioCaps := oarCapabilities{dexoar.DeclaredCapabilities{MCPTransports: []string{"stdio"}}}
	if got := stdioCaps.bridgeMode(b); got != oarStdio {
		t.Fatalf("bridgeMode stdio = %q", got)
	}
	tokenFileCaps := oarCapabilities{dexoar.DeclaredCapabilities{
		MCPTransports:         []string{"stdio"},
		RefusedSessionOptions: map[string]string{"mcpServerCredentials": "unsupported"},
	}}
	if got := tokenFileCaps.bridgeMode(b); got != oarTokenFile {
		t.Fatalf("bridgeMode token-file = %q", got)
	}
	httpCaps := oarCapabilities{dexoar.DeclaredCapabilities{MCPTransports: []string{"http"}}}
	if got := httpCaps.bridgeMode(b); got != oarHTTP {
		t.Fatalf("bridgeMode http = %q", got)
	}
}

func TestEngineDexOARIgnoresChildAgentEvents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "child-events.mjs")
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
      send({ jsonrpc: "2.0", id: req.id, result: { handleId: p.handleId, sessionId: "root-1", runtimeId: p.runtimeId, capabilities: { session: {}, methods: {} } } });
      break;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "root-1", event: { kind: "text_delta", agentPath: ["child"], text: "child-noise" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "root-1", event: { kind: "turn_ended", agentPath: ["child"], outcome: { kind: "failed", reason: "child-boom" } } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "root-1", event: { kind: "text_delta", text: "root-answer" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "root-1", event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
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
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}})
	a.Catalog.dexoarCfg = dexoar.Config{ScriptPath: script}
	p := ProviderSettings{ID: "dexoar-child", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m"}}
	if op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	} else if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure failures=%+v err=%v", failures, err)
	}
	b, err := a.pinCLI(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "dex-oar", "demo"
	answer, failure := a.PromptCLI(t.Context(), b, CLIPrompt{
		Request: CLIRequest{Target: &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}, EntryKind: "dex.user", Text: "hi"},
	}, CLIStream{}, fixtureCLIHooks(&b))
	if failure != "" || answer != "root-answer" {
		t.Fatalf("got answer=%q failure=%q, want root-answer", answer, failure)
	}
}

func TestBuildOARModelsContextWindowResolution(t *testing.T) {
	t.Parallel()

	catalog := newCatalog(false, "")
	defer catalog.Models.Close()
	dir := t.TempDir()
	writeCatalogCache(t, dir, []byte(`{"version":1,"models":[
		{"id":"acme/custom-think-4.5","name":"Custom Think 4.5","contextWindow":400000,"maxOutputTokens":32768},
		{"id":"anthropic/claude-opus-9-9","name":"Claude Opus 9.9","contextWindow":1000000,"maxOutputTokens":65536}
	]}`))
	catalog.modelsDev = newModelsDevStore(dir, "https://catalog.invalid", true)

	p := ProviderSettings{ID: "codex-test", API: "oar", Command: "dex-oar", Args: "codex"}
	res := &dexoar.ModelsResult{
		Kind: "ok",
		Models: []dexoar.ModelEntry{
			// 1. Explicit OAR contextWindow / maxOutputTokens win over models.dev.
			{ID: "acme/custom-think-4.5", DisplayName: "Native OAR", ContextWindow: 256000, MaxOutputTokens: 16000},
			// 2. OAR omits contextWindow; resolvedId matches models.dev.
			{ID: "opus", ResolvedID: "claude-opus-9.9", DisplayName: "Opus Alias"},
			// 3. OAR omits contextWindow; provider + id normalization matches models.dev.
			{ID: "custom-think-4-5", Provider: &dexoar.ModelProvider{ID: "acme"}, DisplayName: "Normalized"},
			// 4. Unknown private model must not get a fake 128000 contextWindow.
			{ID: "internal-private-model-xyz", DisplayName: "Private Model", EffortLevels: []string{"low", "high"}},
		},
	}

	models, err := catalog.buildOARModels(p, oarCapabilities{dexoar.DeclaredCapabilities{Images: true}}, res, CLIBinding{})
	if err != nil {
		t.Fatalf("buildOARModels: %v", err)
	}
	if len(models) != 4 {
		t.Fatalf("len(models) = %d, want 4", len(models))
	}

	if got := models[0].Capabilities; got.ContextWindow != 256000 || got.MaxOutputTokens != 16000 {
		t.Fatalf("native OAR caps = (%d, %d), want (256000, 16000)", got.ContextWindow, got.MaxOutputTokens)
	}
	if got := models[1].Capabilities; got.ContextWindow != 1000000 || got.MaxOutputTokens != 65536 {
		t.Fatalf("resolvedId fallback caps = (%d, %d), want (1000000, 65536)", got.ContextWindow, got.MaxOutputTokens)
	}
	if got := models[2].Capabilities; got.ContextWindow != 400000 || got.MaxOutputTokens != 32768 {
		t.Fatalf("provider+id fallback caps = (%d, %d), want (400000, 32768)", got.ContextWindow, got.MaxOutputTokens)
	}
	if got := models[3].Capabilities; got.ContextWindow != 0 || got.MaxOutputTokens != 0 || !got.SupportsToolUse || !got.SupportsImages {
		t.Fatalf("unknown OAR model caps = %+v, want zero contextWindow/maxOutputTokens (no fake 128k)", got)
	}
	if !models[3].ProviderMeta.Reasoning {
		t.Fatal("unknown OAR model with effortLevels should remain reasoning=true")
	}

	// Static CLI provider models also resolve via models.dev and leave unknown models at 0.
	staticProv := ProviderSettings{
		ID:      "oar-static",
		API:     "oar",
		Command: "dex-oar",
		Args:    "codex",
		Models:  []string{"acme/custom-think-4.5", "unlisted-private-model"},
	}
	op, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{staticProv})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatalf("configure static OAR failures=%+v err=%v", failures, err)
	}
	avail, err := catalog.Available(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]ModelInfo, len(avail))
	for _, item := range avail {
		if item.Provider == staticProv.ID {
			byID[item.ID] = item
		}
	}
	if byID["acme/custom-think-4.5"].ContextWindow != 400000 {
		t.Fatalf("static matched contextWindow = %d, want 400000", byID["acme/custom-think-4.5"].ContextWindow)
	}
	if byID["unlisted-private-model"].ContextWindow != 0 || byID["unlisted-private-model"].MaxOutputTokens != 0 {
		t.Fatalf("static unknown model got fake limits: %+v", byID["unlisted-private-model"])
	}
}

func TestUserResumesWithCurrentDexInstructions(t *testing.T) {
	t.Parallel()
	// Given a connected CLI that needs instructions inline.
	caps := oarCapabilities{dexoar.DeclaredCapabilities{RefusedSessionOptions: map[string]string{"appendSystemPrompt": "unsupported"}}}
	b := CLIBinding{bridge: &cliBridge{prompt: cliPromptSections{dex: []string{dexGuide}}}}
	p := CLIPrompt{Request: CLIRequest{Target: &CLITarget{Instructions: "Owner policy"}, EntryKind: "dex.user", Text: "Fix Go."}, ToolSuffix: " connected", OfflineSuffix: " offline"}
	first, system, hash, _ := prepareOARPrompt(b, p, caps, oarHTTP)
	if hash == "" || !strings.Contains(first, trustBoundary) || !strings.Contains(first, "Owner policy") {
		t.Fatal("missing initial policy")
	}
	// When the same thread resumes, unchanged instructions are omitted.
	b.ExternalID, b.InstructionsHash = "thread", hash
	next, _, same, _ := prepareOARPrompt(b, p, caps, oarHTTP)
	if next != "Fix Go. connected" || same != "" {
		t.Error("unexpected instruction replay")
	}
	p.Request.Target.Instructions = "Updated policy"
	update, _, changed, _ := prepareOARPrompt(b, p, caps, oarHTTP)
	if changed == "" || changed == hash || !strings.Contains(update, "[Updated Bot Instructions]") || !strings.Contains(update, "Updated policy") {
		t.Error("missing changed policy")
	}
	// Then offline fallback uses its own routing and fingerprint.
	offline, _, fallback, _ := prepareOARPrompt(b, p, caps, "")
	if fallback == changed || !strings.Contains(offline, cliNoDexToolNote) || !strings.HasSuffix(offline, " offline") || strings.Contains(offline, "<cli>") {
		t.Error("incorrect offline fallback")
	}
	t.Logf("OAR bytes system=%d inline=%d resume=%d changed=%d offline=%d", len(system), len(first), len(next), len(update), len(offline))
}
