package outbound

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/internal/dexoar"
)

func connectWithDexOAR(t *testing.T, oarCfg dexoar.Config) (*Client, <-chan struct{}) {
	t.Helper()
	serveCtx, stopServe := context.WithCancel(t.Context())
	t.Cleanup(stopServe)
	dialCtx, cancel := context.WithTimeout(serveCtx, 10*time.Second)
	defer cancel()

	accepted := make(chan *Client, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Version}})
		if err != nil {
			t.Error(err)
			return
		}
		client, err := Connect(dialCtx, c, "test-runner")
		if err != nil {
			t.Error(err)
			return
		}
		accepted <- client
	}))
	t.Cleanup(server.Close)

	socket, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(server.URL, "https"), &websocket.DialOptions{ //nolint:bodyclose // WebSocket owns the upgraded connection.
		HTTPClient:   server.Client(),
		Subprotocols: []string{Version},
	})
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	local := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: work})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = serveWithConfig(serveCtx, socket, local, Ready{}, os.Getenv("PATH"), oarCfg, nil)
	}()
	t.Cleanup(func() {
		_ = socket.CloseNow()
		<-stopped
	})

	select {
	case client := <-accepted:
		t.Cleanup(client.Close)
		return client, stopped
	case <-dialCtx.Done():
		t.Fatal(dialCtx.Err())
		return nil, nil
	}
}

func waitFileExists(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out after %s waiting for %s", timeout, path)
		case <-ticker.C:
		}
	}
}

func TestUserCallsEmbeddedDexOAROverOutboundConnection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	client, _ := connectWithDexOAR(t, dexoar.Config{
		CacheDir:    t.TempDir(),
		Env:         []string{"HOME=" + t.TempDir(), "PATH=" + t.TempDir()},
		IdleTimeout: 5 * time.Minute,
	})
	if !client.Info().HasCapability(CapDexOAR) {
		t.Fatalf("Ready missing %q capability: %+v", CapDexOAR, client.Info().Capabilities)
	}

	api := client.DexOAR()
	ping, err := api.Ping(ctx)
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if !ping.OK {
		t.Fatalf("Ping OK = false: %+v", ping)
	}
	if !slices.Contains(ping.Runtimes, "bottega") || !slices.Contains(ping.Runtimes, "pi") {
		t.Fatalf("Expected Bottega and Pi in the remote registry: %v", ping.Runtimes)
	}
	major, err := dexoar.ParseNodeMajor(ping.NodeVersion)
	if err != nil || major < dexoar.MinNodeMajor {
		t.Fatalf("NodeVersion = %q (err=%v), want >= %d", ping.NodeVersion, err, dexoar.MinNodeMajor)
	}

	reports, err := api.Installation(ctx, "codex", 15*time.Second)
	if err != nil {
		t.Fatalf("Installation(codex): %v", err)
	}
	if len(reports) != 1 || reports[0].RuntimeID != "codex" {
		t.Fatalf("unexpected codex report: %+v", reports)
	}

	_, err = api.Installation(ctx, "nonexistent-runtime", 5*time.Second)
	rpcErr, ok := errors.AsType[*dexoar.RPCError](err)
	if !ok {
		t.Fatalf("expected *dexoar.RPCError, got %T: %v", err, err)
	}
	if !strings.Contains(rpcErr.Message, "unknown runtime") {
		t.Fatalf("unexpected RPCError message: %q", rpcErr.Message)
	}
}

func TestUserStreamsDexOARSessionEventsAndCleansUpOnDisconnect(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "closed.marker")
	script := filepath.Join(t.TempDir(), "helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const marker = process.env.CLOSE_MARKER;
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.install":
      if (p.runtimeId !== "opencode" || p.line !== "v1") throw Error("wrong install target");
      send({jsonrpc:"2.0",method:"session.event",params:{handleId:p.handleId,sessionId:p.handleId,event:{kind:"install_progress"}}});
      setTimeout(()=>send({jsonrpc:"2.0",id:req.id,result:{runtimeId:p.runtimeId,result:{kind:"installed"}}}),100);
      break;
    case "session.open":
      send({
        jsonrpc: "2.0",
        method: "session.event",
        params: { handleId: p.handleId, sessionId: "sess-r1", event: { kind: "opened_early" } },
      });
      setTimeout(() => {
        send({
          jsonrpc: "2.0",
          id: req.id,
          result: {
            handleId: p.handleId,
            sessionId: "sess-r1",
            runtimeId: p.runtimeId,
            capabilities: {
              session: { queue: { durable: false }, attribution: "none", images: true },
              methods: { steer: true, withdraw: true, compact: true, configure: true, stopTask: true },
            },
          },
        });
      }, 20);
      break;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted", seq: 1, requestId: "in-1" } });
      break;
    case "session.compact":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "completed" } });
      break;
    case "fail.typed":
      send({
        jsonrpc: "2.0",
        id: req.id,
        error: { code: -32000, message: "bad option", data: { name: "UnsupportedOptionError", code: "unsupported" } },
      });
      break;
    case "session.close":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true, handleId: p.handleId } });
      break;
  }
});
rl.on("close", () => {
  fs.writeFileSync(marker, "closed");
  process.exit(0);
});
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	client, stopped := connectWithDexOAR(t, dexoar.Config{
		ScriptPath: script,
		Env:        append(os.Environ(), "CLOSE_MARKER="+marker),
	})

	api := client.DexOAR()
	events := make(chan dexoar.SessionEvent, 4)
	// The same connection must route progress to the install handle.
	install, err := api.Manage(ctx, "install", dexoar.InstallParams{RuntimeID: "opencode", Line: "v1"}, func(ev dexoar.SessionEvent) { events <- ev })
	if err != nil || install.Result.Kind != "installed" {
		t.Fatalf("remote install: %+v, %v", install, err)
	}
	select {
	case ev := <-events:
		if !strings.Contains(string(ev.Event), "install_progress") {
			t.Fatalf("unexpected progress: %s", ev.Event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing remote install progress")
	}
	openRes, err := api.OpenSession(ctx, dexoar.OpenParams{
		RuntimeID: "codex",
		Cwd:       ".",
	}, func(ev dexoar.SessionEvent) {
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
		if ev.HandleID != openRes.HandleID || ev.SessionID != "sess-r1" || body.Kind != "opened_early" {
			t.Fatalf("unexpected early event: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not receive early dexoar-event notification")
	}

	if inRes, err := api.Input(ctx, dexoar.InputParams{HandleID: openRes.HandleID, Text: "hi"}); err != nil || inRes.Kind != "accepted" {
		t.Fatalf("Input = (%+v, %v), want accepted", inRes, err)
	}
	if comp, err := api.Compact(ctx, dexoar.CompactParams{HandleID: openRes.HandleID}); err != nil || comp.Kind != "completed" {
		t.Fatalf("Compact = (%+v, %v), want completed", comp, err)
	}

	err = api.Call(ctx, "fail.typed", nil, nil)
	rpcErr, ok := errors.AsType[*dexoar.RPCError](err)
	if !ok {
		t.Fatalf("expected *dexoar.RPCError, got %T: %v", err, err)
	}
	if rpcErr.ErrorName() != "UnsupportedOptionError" || rpcErr.ErrorCode() != "unsupported" {
		t.Fatalf("unexpected RPCError metadata: name=%q code=%q", rpcErr.ErrorName(), rpcErr.ErrorCode())
	}

	// Disconnecting the WebSocket must tear down the remote dex-oar daemon.
	client.Close()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for server session teardown after disconnect")
	}
	waitFileExists(t, marker, 5*time.Second)
}

func TestRemoteDexOARRejectsOldAgentWithoutCapability(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Version}})
		if err != nil {
			t.Error(err)
			return
		}
		conn := jsonrpc2.NewConn(r.Context(), NewStream(r.Context(), socket), jsonrpc2.HandlerWithError(func(context.Context, *jsonrpc2.Conn, *jsonrpc2.Request) (any, error) {
			return nil, errors.New("unexpected call")
		}))
		defer func() { _ = conn.Close() }()
		_ = conn.Notify(r.Context(), MethodReady, Ready{
			OS:           "linux",
			Arch:         "amd64",
			Capabilities: []string{CapDesktopStatus},
		})
		<-conn.DisconnectNotify()
	}))
	t.Cleanup(server.Close)

	socket, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https"), &websocket.DialOptions{ //nolint:bodyclose // WebSocket owns the upgraded connection.
		HTTPClient:   server.Client(),
		Subprotocols: []string{Version},
	})
	if err != nil {
		t.Fatal(err)
	}
	client, err := Connect(ctx, socket, "old-runner")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)

	if _, err := client.DexOAR().Ping(ctx); !errors.Is(err, ErrDexOARUnsupported) {
		t.Fatalf("Ping on old agent error = %v, want ErrDexOARUnsupported", err)
	}
}

func TestUserReceivesQueuedOARTerminalBeforeDisconnect(t *testing.T) {
	t.Parallel()
	client, _ := connectWithDexOAR(t, dexoar.Config{})
	events := make(chan dexoar.SessionEvent)
	client.registerDexOARStream("turn", func(ev dexoar.SessionEvent) {
		select {
		case events <- ev:
		case <-t.Context().Done():
		}
	})
	terminal := dexoar.SessionEvent{HandleID: "turn", Event: []byte(`{"kind":"turn_ended"}`)}
	if !client.oarListeners["turn"].send(terminal) {
		t.Fatal("terminal event rejected")
	}
	client.Close()
	for _, want := range []string{string(terminal.Event), ""} {
		select {
		case ev := <-events:
			if ev.HandleID != "turn" || ev.Disconnected != (want == "") || string(ev.Event) != want {
				t.Fatalf("got %+v, want %q", ev, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing event %q", want)
		}
	}
}
