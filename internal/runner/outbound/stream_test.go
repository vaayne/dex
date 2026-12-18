package outbound_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/sourcegraph/jsonrpc2"
)

func TestUserSeesRunnerDesktopStatus(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Supported {
		t.Fatalf("desktop not supported on this platform: %+v", status)
	}
	if status.Running {
		t.Fatal("desktop reported running without TailRemote")
	}
	if status.Hint == "" {
		t.Fatal("no hint describing how to enable the desktop server")
	}
}

func TestUserSeesRunningDesktopAndTailRemoteLink(t *testing.T) {
	// Given a companion tailremote binary that reports a running desktop URL.
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'URL:       https://runner.example.ts.net:7443/'\n"
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || status.Port != 0 {
		t.Fatal("expected TailRemote without a port")
	}
	if !strings.Contains(status.TailRemoteURL, "https://runner.example.ts.net:7443") {
		t.Fatal("unexpected Viewer URL")
	}
}

type discardStreamHandler struct{}

func (discardStreamHandler) Handle(_ context.Context, _ *jsonrpc2.Conn, _ *jsonrpc2.Request) {}

func TestUserGetsUpgradeHintFromOldAgentWithoutStreaming(t *testing.T) {
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), discardStreamHandler{})
		defer func() { _ = conn.Close() }()
		// An old agent: ready with no capabilities.
		_ = conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64"})
		<-conn.DisconnectNotify()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Supported || !strings.Contains(status.Hint, "Update dex-agent") {
		t.Fatalf("status = %+v, want unsupported with update hint", status)
	}
}

func TestUserCannotOpenLegacyDesktopStream(t *testing.T) {
	raw := rawAgentConn(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	var none any
	err := raw.Call(ctx, outbound.MethodStreamOpen, outbound.StreamOpenParams{Tag: 77, Stream: 77, Port: outbound.DefaultDesktopPort}, &none)
	if err == nil || !strings.Contains(err.Error(), "outside the VNC display range") {
		t.Fatalf("agent stream-open error = %v, want VNC range refusal", err)
	}
}

func rawAgentConn(t *testing.T) *jsonrpc2.Conn {
	t.Helper()
	serveCtx, cancelServe := context.WithCancel(t.Context())
	t.Cleanup(cancelServe)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
		if err != nil {
			t.Error(err)
			return
		}
		go func() {
			_ = outbound.Serve(serveCtx, socket, node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: t.TempDir()}))
		}()
	}))
	t.Cleanup(server.Close)
	dialCtx, cancelDial := context.WithTimeout(serveCtx, 15*time.Second)
	defer cancelDial()
	socket, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(server.URL, "https"), &websocket.DialOptions{HTTPClient: server.Client(), Subprotocols: []string{outbound.Version}}) //nolint:bodyclose
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.CloseNow() })
	connCtx := context.WithoutCancel(dialCtx)
	return jsonrpc2.NewConn(connCtx, outbound.NewStream(connCtx, socket), discardStreamHandler{})
}
