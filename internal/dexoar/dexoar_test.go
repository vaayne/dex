package dexoar

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/cliproc"
)

func waitUntil(t *testing.T, deadline time.Duration, cond func() bool, desc string) {
	t.Helper()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out after %s waiting for %s", deadline, desc)
		case <-ticker.C:
		}
	}
}

func writeHelperScript(t *testing.T, name, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatalf("write helper script %s: %v", name, err)
	}
	return path
}

func TestExtractEmbeddedBundleAndDeduplicates(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	digest := BundleDigest()
	if len(digest) != 64 {
		t.Fatalf("expected 64-char sha256 digest, got %q", digest)
	}

	const workers = 6
	paths := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			paths[i], errs[i] = Extract(dir)
		})
	}
	wg.Wait()

	wantName := "dex-oar-" + digest[:16] + ".mjs"
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d extract failed: %v", i, errs[i])
		}
		if filepath.Base(paths[i]) != wantName {
			t.Fatalf("worker %d got path %q, want suffix %q", i, paths[i], wantName)
		}
		if paths[i] != paths[0] {
			t.Fatalf("worker %d got %q, want %q", i, paths[i], paths[0])
		}
	}
	info, err := os.Stat(paths[0])
	if err != nil {
		t.Fatalf("stat extracted bundle: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("extracted bundle is empty")
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("extracted bundle perm = %o, want 600", perm)
	}
	// Second call reuses the existing file.
	again, err := Extract(dir)
	if err != nil {
		t.Fatalf("second extract failed: %v", err)
	}
	if again != paths[0] {
		t.Fatalf("second extract path = %q, want %q", again, paths[0])
	}
}

func TestParseNodeMajor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{in: "v24.14.1\n", want: 24},
		{in: "v26.11.1", want: 26},
		{in: "22.5.0", want: 22},
		{in: "v24", want: 24},
		{in: "", wantErr: true},
		{in: "v0.1.0", wantErr: true},
		{in: "not-a-version", wantErr: true},
		{in: "v-1.0.0", wantErr: true},
	}
	for _, tc := range cases {
		got, err := ParseNodeMajor(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseNodeMajor(%q) = %d, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseNodeMajor(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseNodeMajor(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestClientPingAndProbeRealBundle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	client, err := Start(ctx, Config{CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	api := client.API()
	ping, err := api.Ping(ctx)
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if !ping.OK {
		t.Fatalf("Ping OK = false: %+v", ping)
	}
	if len(ping.Runtimes) == 0 {
		t.Fatalf("Ping returned no runtimes: %+v", ping)
	}
	if !slices.Contains(ping.Runtimes, "pi") {
		t.Fatalf("Ping runtimes missing pi: %+v", ping.Runtimes)
	}
	major, err := ParseNodeMajor(ping.NodeVersion)
	if err != nil || major < MinNodeMajor {
		t.Fatalf("Ping NodeVersion = %q (err=%v), want >= %d", ping.NodeVersion, err, MinNodeMajor)
	}

	reports, err := api.Installation(ctx, "codex", 15*time.Second)
	if err != nil {
		t.Fatalf("Installation(codex): %v", err)
	}
	if len(reports) != 1 || reports[0].RuntimeID != "codex" {
		t.Fatalf("unexpected codex report: %+v", reports)
	}

	piReports, err := api.Installation(ctx, "pi", 15*time.Second)
	if err != nil {
		t.Fatalf("Installation(pi): %v", err)
	}
	if len(piReports) != 1 || piReports[0].RuntimeID != "pi" {
		t.Fatalf("unexpected pi report: %+v", piReports)
	}
	if piReports[0].Error != "" || piReports[0].Installation == nil {
		t.Fatalf("pi installation error or missing snapshot: %+v", piReports[0])
	}
	if piReports[0].Installation.Kind == "unsupported" {
		t.Fatalf("pi installation unexpectedly unsupported: %+v", piReports[0].Installation)
	}

	_, err = api.Installation(ctx, "nonexistent-runtime", 5*time.Second)
	rpcErr, ok := errors.AsType[*RPCError](err)
	if !ok {
		t.Fatalf("expected *RPCError for unknown runtime, got %T: %v", err, err)
	}
	if !strings.Contains(rpcErr.Message, "unknown runtime") {
		t.Fatalf("unexpected RPCError message: %q", rpcErr.Message)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := api.Ping(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ping after Close error = %v, want ErrClosed", err)
	}
}

func TestClientConcurrentCallsAndStreamingNotifications(t *testing.T) {
	t.Parallel()
	script := writeHelperScript(t, "rpc-helper.mjs", `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "echo": {
      const delay = p.delayMs ?? 0;
      setTimeout(() => {
        send({ jsonrpc: "2.0", id: req.id, result: { n: p.n, payload: p.payload ?? "" } });
      }, delay);
      break;
    }
    case "fail.typed":
      send({
        jsonrpc: "2.0",
        id: req.id,
        error: { code: -32000, message: "bad option", data: { name: "UnsupportedOptionError", code: "unsupported", reason: "in_use" } },
      });
      break;
    case "session.open":
      // Emit an event before replying to session.open to verify pre-registered handleId listener.
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: "sess-1", event: { kind: "opened_early" } },
      });
      setTimeout(() => {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            handleId: p.handleId,
            sessionId: "sess-1",
            runtimeId: p.runtimeId,
            capabilities: {
              session: { queue: { durable: false }, attribution: "none", images: true },
              methods: { steer: true, withdraw: true, compact: true, configure: true, stopTask: true },
            },
          },
        });
      }, 20);
      break;
    case "session.input": {
      const ok = p.images?.[0]?.path === "/tmp/a.png";
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: ok ? { kind: "accepted" } : { kind: "rejected", reason: "missing image path" },
      });
      break;
    }
    case "session.compact":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { kind: "completed" },
      });
      break;
    case "session.configure":
    case "session.stopTask":
    case "session.abort":
      send({
        jsonrpc: "2.0",
        id: req.id,
        result: { kind: "accepted" },
      });
      break;
    case "session.close":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`)

	ctx := t.Context()
	client, err := Start(ctx, Config{ScriptPath: script})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = client.Close() }()

	// 10 concurrent out-of-order calls including a >128 KB payload.
	const count = 10
	big := strings.Repeat("x", 140<<10)
	var wg sync.WaitGroup
	errs := make([]error, count)
	for i := range count {
		wg.Go(func() {
			payload := ""
			if i == 0 {
				payload = big
			}
			var out struct {
				N       int    `json:"n"`
				Payload string `json:"payload"`
			}
			err := client.Call(ctx, "echo", map[string]any{
				"n":       i,
				"delayMs": (count - i) * 10,
				"payload": payload,
			}, &out)
			if err != nil {
				errs[i] = err
				return
			}
			if out.N != i || out.Payload != payload {
				errs[i] = fmt.Errorf("echo %d mismatch: got n=%d len=%d", i, out.N, len(out.Payload))
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}

	// Pre-reply open-time event ordering.
	events := make(chan SessionEvent, 4)
	openRes, err := client.OpenSession(ctx, OpenParams{
		RuntimeID: "codex",
		Cwd:       t.TempDir(),
	}, func(ev SessionEvent) {
		events <- ev
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	select {
	case ev := <-events:
		var body struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(ev.Event, &body); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if ev.HandleID != openRes.HandleID || ev.SessionID != "sess-1" || body.Kind != "opened_early" {
			t.Fatalf("unexpected early event: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not receive pre-reply session.event")
	}

	// Verify typed session control methods including images.
	api := client.API()
	inRes, err := api.Input(ctx, InputParams{
		HandleID: openRes.HandleID,
		Text:     "hello",
		Mode:     "input",
		InputID:  "in-1",
		Images:   []InputImage{{Path: "/tmp/a.png", MediaType: "image/png"}},
	})
	if err != nil || inRes.Kind != "accepted" {
		t.Fatalf("Input = (%+v, %v), want accepted", inRes, err)
	}
	if comp, err := api.Compact(ctx, CompactParams{HandleID: openRes.HandleID, TimeoutMS: 1000}); err != nil || comp.Kind != "completed" {
		t.Fatalf("Compact = (%+v, %v), want completed", comp, err)
	}
	if cfgRes, err := api.Configure(ctx, ConfigureParams{HandleID: openRes.HandleID, Model: "m1", Effort: "high"}); err != nil || cfgRes.Kind != "accepted" {
		t.Fatalf("Configure = (%+v, %v), want accepted", cfgRes, err)
	}
	if stRes, err := api.StopTask(ctx, StopTaskParams{HandleID: openRes.HandleID, TaskID: "t-1"}); err != nil || stRes.Kind != "accepted" {
		t.Fatalf("StopTask = (%+v, %v), want accepted", stRes, err)
	}
	if abRes, err := api.Abort(ctx, openRes.HandleID); err != nil || abRes.Kind != "accepted" {
		t.Fatalf("Abort = (%+v, %v), want accepted", abRes, err)
	}
	if err := client.CloseSession(ctx, openRes.HandleID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}

	// Structured RPC error metadata.
	err = client.Call(ctx, "fail.typed", nil, nil)
	rpcErr, ok := errors.AsType[*RPCError](err)
	if !ok {
		t.Fatalf("expected *RPCError, got %T: %v", err, err)
	}
	if rpcErr.ErrorName() != "UnsupportedOptionError" || rpcErr.ErrorCode() != "unsupported" || rpcErr.ErrorReason() != "in_use" {
		t.Fatalf("unexpected RPCError metadata: name=%q code=%q reason=%q", rpcErr.ErrorName(), rpcErr.ErrorCode(), rpcErr.ErrorReason())
	}
	archived := &RPCError{Data: jsontext.Value(`{"name":"SessionUnavailableError","reason":"archived"}`)}
	if archived.ErrorReason() != "archived" || (&RPCError{}).ErrorReason() != "" || (&RPCError{Data: jsontext.Value(`{`)}).ErrorReason() != "" {
		t.Fatalf("unexpected archived/empty ErrorReason: %q", archived.ErrorReason())
	}
}

func TestClientCrashFailsPendingCallsAndSupervisorRestarts(t *testing.T) {
	t.Parallel()
	script := writeHelperScript(t, "crash-helper.mjs", `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const req = JSON.parse(line);
  if (req.method === "pid") {
    process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: req.id, result: { pid: process.pid } }) + "\n");
  } else if (req.method === "hang_then_crash") {
    setTimeout(() => {
      process.stderr.write("fatal boom detail\n");
      process.exit(42);
    }, 30);
  }
});
rl.on("close", () => process.exit(0));
`)

	ctx := t.Context()
	sup := NewSupervisor(Config{ScriptPath: script})
	defer func() { _ = sup.Close() }()

	c1, err := sup.Client(ctx)
	if err != nil {
		t.Fatalf("first Client: %v", err)
	}
	var p1 struct {
		PID int `json:"pid"`
	}
	if err := c1.Call(ctx, "pid", nil, &p1); err != nil {
		t.Fatalf("first pid call: %v", err)
	}

	err = c1.Call(ctx, "hang_then_crash", nil, nil)
	if err == nil {
		t.Fatal("expected error from crashing call")
	}
	if !strings.Contains(err.Error(), "fatal boom detail") {
		t.Fatalf("expected stderr tail in error, got: %v", err)
	}
	waitUntil(t, 5*time.Second, func() bool {
		select {
		case <-c1.Done():
			return true
		default:
			return false
		}
	}, "crashed client Done channel")

	c2, err := sup.Client(ctx)
	if err != nil {
		t.Fatalf("restarted Client: %v", err)
	}
	var p2 struct {
		PID int `json:"pid"`
	}
	if err := c2.Call(ctx, "pid", nil, &p2); err != nil {
		t.Fatalf("second pid call: %v", err)
	}
	if p2.PID == p1.PID {
		t.Fatalf("expected new daemon PID after crash, both were %d", p1.PID)
	}
}

func TestSupervisorIdleReapAndRestart(t *testing.T) {
	t.Parallel()
	script := writeHelperScript(t, "idle-helper.mjs", `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const req = JSON.parse(line);
  process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: req.id, result: { pid: process.pid } }) + "\n");
});
rl.on("close", () => process.exit(0));
`)

	ctx := t.Context()
	sup := NewSupervisor(Config{
		ScriptPath:  script,
		IdleTimeout: 120 * time.Millisecond,
	})

	c1, err := sup.Client(ctx)
	if err != nil {
		t.Fatalf("first Client: %v", err)
	}
	var p1 struct {
		PID int `json:"pid"`
	}
	if err := c1.Call(ctx, "pid", nil, &p1); err != nil {
		t.Fatalf("first pid call: %v", err)
	}
	if !sup.Running() {
		t.Fatal("expected supervisor to report Running=true")
	}

	waitUntil(t, 5*time.Second, func() bool {
		return !sup.Running()
	}, "idle daemon reap")

	c2, err := sup.Client(ctx)
	if err != nil {
		t.Fatalf("restarted Client: %v", err)
	}
	var p2 struct {
		PID int `json:"pid"`
	}
	if err := c2.Call(ctx, "pid", nil, &p2); err != nil {
		t.Fatalf("second pid call: %v", err)
	}
	if p2.PID == p1.PID {
		t.Fatalf("expected new daemon PID after idle reap, both were %d", p1.PID)
	}

	if err := sup.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := sup.Client(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Client after Close error = %v, want ErrClosed", err)
	}
}

func TestClientGracefulShutdownOnCloseAndProcessGroupCleanup(t *testing.T) {
	t.Parallel()

	t.Run("graceful stdin close", func(t *testing.T) {
		t.Parallel()
		script := writeHelperScript(t, "graceful.mjs", `
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const req = JSON.parse(line);
  process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: req.id, result: { ok: true } }) + "\n");
});
rl.on("close", () => process.exit(0));
`)
		client, err := Start(t.Context(), Config{
			ScriptPath:       script,
			GracefulShutdown: 2 * time.Second,
			KillTimeout:      500 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		pgid := client.Pgid()
		if err := client.Call(t.Context(), "ping", nil, nil); err != nil {
			t.Fatalf("ping: %v", err)
		}
		if err := client.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if cliproc.GroupExists(pgid) {
			t.Fatalf("process group %d still exists after graceful Close", pgid)
		}
	})

	t.Run("stubborn process killed by pgid", func(t *testing.T) {
		t.Parallel()
		script := writeHelperScript(t, "stubborn.mjs", `
import readline from "node:readline";
process.on("SIGTERM", () => {});
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const req = JSON.parse(line);
  process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: req.id, result: { ok: true } }) + "\n");
});
// Intentionally ignore stdin close and keep event loop alive.
setInterval(() => {}, 10000);
`)
		ctx := t.Context()
		client, err := Start(ctx, Config{
			ScriptPath:       script,
			GracefulShutdown: 100 * time.Millisecond,
			KillTimeout:      100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		pgid := client.Pgid()
		if err := client.Call(ctx, "ping", nil, nil); err != nil {
			t.Fatalf("ping: %v", err)
		}
		closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- client.Close() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Close: %v", err)
			}
		case <-closeCtx.Done():
			t.Fatal("Close timed out waiting for stubborn process group to die")
		}
		if cliproc.GroupExists(pgid) {
			t.Fatalf("process group %d still exists after forced Close", pgid)
		}
	})
}

func TestRunningPhaseUnmarshal(t *testing.T) {
	t.Parallel()

	var strPhase RunningPhase
	if err := json.Unmarshal([]byte(`"thinking"`), &strPhase); err != nil {
		t.Fatalf("unmarshal string phase: %v", err)
	}
	if strPhase.Kind != "thinking" || strPhase.Tool != "" {
		t.Fatalf("got %+v, want thinking", strPhase)
	}

	var toolPhase RunningPhase
	if err := json.Unmarshal([]byte(`{"tool":"bash","callId":"c1","writing":true}`), &toolPhase); err != nil {
		t.Fatalf("unmarshal tool phase: %v", err)
	}
	if toolPhase.Kind != "tool" || toolPhase.Tool != "bash" {
		t.Fatalf("got %+v, want tool bash", toolPhase)
	}

	nullPhase := RunningPhase{Kind: "thinking", Tool: "old"}
	if err := json.Unmarshal([]byte(`null`), &nullPhase); err != nil {
		t.Fatalf("unmarshal null phase: %v", err)
	}
	if nullPhase != (RunningPhase{}) {
		t.Fatalf("got %+v, want zero RunningPhase", nullPhase)
	}
}

func TestAPIInspectAndFork(t *testing.T) {
	t.Parallel()
	script := writeHelperScript(t, "inspect-fork.mjs", `
import readline from "node:readline";
let openedFork = null;
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const reply = (result) => process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: req.id, result }) + "\n");
  switch (req.method) {
    case "session.open":
      openedFork = req.params.fork ?? null;
      reply({
        handleId: req.params.handleId || "h1",
        sessionId: openedFork ? "forked-id" : "src-id",
        runtimeId: req.params.runtimeId,
        capabilities: {
          session: { queue: { durable: false } },
          methods: { contextBreakdown: true, resources: true, stopTask: true },
        },
      });
      break;
    case "session.status":
      reply({ seq: 7, value: { kind: "running", phase: { tool: "read", callId: "call-1" }, lastEventAt: 1234 } });
      break;
    case "session.contextBreakdown":
      reply({
        tokens: 1500,
        contextWindow: 200000,
        categories: [
          { name: "System prompt", tokens: 500, kind: "used" },
          { name: "MCP tools", tokens: 1000, kind: "used", items: [{ name: "dex__search", tokens: 1000 }] },
        ],
      });
      break;
    case "session.resources":
      reply({ scope: "shared_process", rss: 104857600, processes: 3 });
      break;
    case "session.close":
      reply({ ok: true, handleId: req.params.handleId });
      break;
    default:
      reply({ ok: true, openedFork });
  }
});
`)
	client, err := Start(t.Context(), Config{ScriptPath: script})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = client.Close() }()

	api := NewAPI(client)
	res, err := api.OpenSession(t.Context(), OpenParams{
		RuntimeID: "claude",
		Cwd:       t.TempDir(),
		Resume:    "src-id",
		Fork:      &SessionFork{Through: "turn-42"},
	}, nil)
	if err != nil {
		t.Fatalf("OpenSession fork: %v", err)
	}
	if res.SessionID != "forked-id" || !res.Capabilities.Methods.ContextBreakdown || !res.Capabilities.Methods.Resources {
		t.Fatalf("unexpected open result: %+v", res)
	}

	var check struct {
		OpenedFork *SessionFork `json:"openedFork"`
	}
	if err := api.Call(t.Context(), "check", nil, &check); err != nil {
		t.Fatalf("check: %v", err)
	}
	if check.OpenedFork == nil || check.OpenedFork.Through != "turn-42" {
		t.Fatalf("openedFork = %+v, want turn-42", check.OpenedFork)
	}

	status, err := api.Status(t.Context(), res.HandleID)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Seq != 7 || status.Value.Kind != "running" || status.Value.Phase == nil || status.Value.Phase.Kind != "tool" || status.Value.Phase.Tool != "read" {
		t.Fatalf("unexpected status: %+v", status)
	}

	bd, err := api.ContextBreakdown(t.Context(), res.HandleID)
	if err != nil || bd == nil || bd.Tokens != 1500 || len(bd.Categories) != 2 || len(bd.Categories[1].Items) != 1 {
		t.Fatalf("unexpected breakdown: %+v, %v", bd, err)
	}

	rs, err := api.Resources(t.Context(), res.HandleID)
	if err != nil || rs == nil || rs.RSS != 104857600 || rs.Processes != 3 || rs.Scope != "shared_process" {
		t.Fatalf("unexpected resources: %+v, %v", rs, err)
	}

	if err := api.CloseSession(t.Context(), res.HandleID); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
}

func TestUserStalledCLIInputWriteTimesOut(t *testing.T) {
	t.Parallel()
	// Given a daemon pipe whose reader has stopped consuming input.
	script := writeHelperScript(t, "stalled.mjs", "setInterval(() => {}, 1000)")
	client, err := Start(t.Context(), Config{ScriptPath: script, GracefulShutdown: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// Fill the pipe without spending the write deadline constructing a multi-MiB request.
	input := InputParams{Text: strings.Repeat("x", 256<<10)}
	result := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		result <- client.Call(ctx, "session.input", input, nil)
	}()
	// Then the caller can stop waiting without a reply.
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("write: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("steer blocked writing to daemon after deadline")
	}
	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("daemon with partial input remained available")
	}
}

func TestCloseDuringSlowOpenWaitsDisposesAndKeepsCountsExact(t *testing.T) {
	t.Parallel()
	absIndex, err := filepath.Abs("src/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "hook-wrapper.mjs")
	statsFile := filepath.Join(dir, "stats.json")
	startedFile := filepath.Join(dir, "open.started")
	gateFile := filepath.Join(dir, "open.release")

	oarStub := `
import fs from "node:fs";
let seq = 0, opensCount = 0, disposeCalls = 0;
const liveIds = new Set();
const save = () => {
  const tmp = process.env.STATS_FILE + ".tmp";
  fs.writeFileSync(tmp, JSON.stringify({ opens: opensCount, disposeCalls, live: liveIds.size }));
  fs.renameSync(tmp, process.env.STATS_FILE);
};
const rt = {
  id: "synth",
  installation: async () => ({ kind: "available", version: "1.0" }),
  session: async (inst, opts) => {
    if (opts.resume === "slow-thread") {
      fs.writeFileSync(process.env.OPEN_STARTED, "1");
      await new Promise((resolve) => {
        const timer = setInterval(() => {
          if (fs.existsSync(process.env.SLOW_GATE)) { clearInterval(timer); resolve(); }
        }, 5);
      });
    }
    const sid = opts.resume || ("auto-" + (++seq));
    liveIds.add(sid);
    opensCount++;
    save();
    return {
      id: sid,
      capabilities: { queue: { durable: false } },
      events: () => () => {},
      dispose: async () => { disposeCalls++; liveIds.delete(sid); save(); },
    };
  },
};
export const defaultRuntimes = { list: () => [rt] };
export const createRuntimeRegistry = (rts) => ({
  get: (id) => [...rts].find((r) => r.id === id),
  list: () => [...rts],
});
export const createPiRuntime = () => ({});
export const installedSessionCapabilities = () => ({});
`
	wrapperSrc := `
import { registerHooks } from "node:module";
import fs from "node:fs";
const oarSource = fs.readFileSync(process.env.OAR_STUB_FILE, "utf8");
registerHooks({
  resolve(spec, ctx, next) {
    if (spec === "@botiverse/oar") return { url: "synth:oar-stub", shortCircuit: true };
    if (spec === "./managed" || spec.endsWith("/managed")) return { url: "synth:managed-stub", shortCircuit: true };
    return next(spec, ctx);
  },
  load(url, ctx, next) {
    if (url === "synth:managed-stub") {
      return { format: "module", shortCircuit: true, source: "export const managedPackage=()=>null; export const executableTarget=()=>''; export const writesSharedPrefix=()=>false;" };
    }
    if (url === "synth:oar-stub") return { format: "module", shortCircuit: true, source: oarSource };
    return next(url, ctx);
  },
});
await import(process.env.INDEX_TS);
`
	oarFile := filepath.Join(dir, "oar-stub.mjs")
	if err := os.WriteFile(oarFile, []byte(oarStub), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte(wrapperSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(statsFile)

	client, err := Start(t.Context(), Config{
		ScriptPath: wrapper,
		Env: append(os.Environ(),
			"INDEX_TS="+absIndex, "OAR_STUB_FILE="+oarFile, "STATS_FILE="+statsFile,
			"OPEN_STARTED="+startedFile, "SLOW_GATE="+gateFile),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = client.Close() }()
	api := client.API()
	cwd := t.TempDir()

	type openResult struct {
		res OpenResult
		err error
	}
	openCh := make(chan openResult, 1)
	go func() {
		res, err := client.OpenSession(t.Context(), OpenParams{HandleID: "h-slow", RuntimeID: "synth", Cwd: cwd, Resume: "slow-thread"}, nil)
		openCh <- openResult{res, err}
	}()
	waitUntil(t, 10*time.Second, func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	}, "slow session.open dispatched to daemon")

	// Send session.close synchronously on the stdin pipe so it precedes Ping on the
	// daemon side without goroutine write-order races, and await its reply channel.
	closeID := client.nextID.Add(1)
	closeReply := make(chan rpcReply, 1)
	client.pendingMu.Lock()
	client.pending[closeID] = closeReply
	client.pendingMu.Unlock()
	closeLine, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: closeID, Method: "session.close", Params: handleParams{HandleID: "h-slow"}})
	if err != nil {
		t.Fatal(err)
	}
	closeLine = append(closeLine, '\n')
	client.writeMu.Lock()
	_, writeErr := client.stdin.Write(closeLine)
	client.writeMu.Unlock()
	if writeErr != nil {
		t.Fatalf("write session.close: %v", writeErr)
	}
	// Ping reply guarantees the daemon processed session.close up to its first await.
	if _, err := api.Ping(t.Context()); err != nil {
		t.Fatalf("Ping after session.close: %v", err)
	}
	select {
	case <-closeReply:
		t.Fatal("session.close returned before in-flight open finished")
	default:
	}
	if err := os.WriteFile(gateFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-openCh:
		rpcErr, ok := errors.AsType[*RPCError](r.err)
		if !ok || !strings.Contains(rpcErr.Message, "session open canceled") {
			t.Fatalf("canceled late OpenSession = (%+v, %v), want session open canceled RPCError", r.res, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late OpenSession did not return")
	}
	select {
	case reply := <-closeReply:
		if reply.err != nil {
			t.Fatalf("CloseSession on opening handle failed: %v", reply.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session.close did not wake after late open disposed")
	}
	readStats := func() (s struct {
		Opens        int `json:"opens"`
		DisposeCalls int `json:"disposeCalls"`
		Live         int `json:"live"`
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
	if s := readStats(); s.Opens != 1 || s.DisposeCalls != 1 || s.Live != 0 {
		t.Fatalf("late writer was not disposed exactly once: %+v", s)
	}
	if got := client.activeSessions.Load(); got != 0 {
		t.Fatalf("activeSessions after canceled open + close = %d, want 0", got)
	}

	// Shared client activeSessions must only decrement once per tracked handle.
	for _, id := range []string{"h-keep", "h-close"} {
		if _, err := client.OpenSession(t.Context(), OpenParams{HandleID: id, RuntimeID: "synth", Cwd: cwd, Resume: "resume-" + id}, nil); err != nil {
			t.Fatalf("OpenSession %s: %v", id, err)
		}
	}
	if got := client.activeSessions.Load(); got != 2 {
		t.Fatalf("activeSessions with two live sessions = %d, want 2", got)
	}
	if err := client.CloseSession(t.Context(), "h-slow"); err == nil {
		t.Fatal("expected session not found closing already disposed handle")
	}
	if err := client.CloseSession(t.Context(), "h-close"); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseSession(t.Context(), "h-close"); err == nil {
		t.Fatal("expected session not found on duplicate close")
	}
	cctx, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	if _, err := client.OpenSession(cctx, OpenParams{HandleID: "h-pre", RuntimeID: "synth", Cwd: cwd}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled OpenSession err = %v", err)
	}
	if got := client.activeSessions.Load(); got != 1 {
		t.Fatalf("activeSessions leaked/double-decremented other session: %d, want 1", got)
	}
	if err := client.CloseSession(t.Context(), "h-keep"); err != nil {
		t.Fatal(err)
	}
	if got := client.activeSessions.Load(); got != 0 {
		t.Fatalf("final activeSessions = %d, want 0", got)
	}
	if s := readStats(); s.Live != 0 {
		t.Fatalf("live daemon sessions remain: %+v", s)
	}
}
