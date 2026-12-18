package outbound_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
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

// listenLoopback binds a test listener with context (the linter forbids net.Listen).
func listenLoopback(ctx context.Context, address string) (net.Listener, error) {
	config := net.ListenConfig{}
	return config.Listen(ctx, "tcp", address)
}

// bindVNC finds a free loopback port in the VNC display range the agent accepts.
func bindVNC(t *testing.T) (net.Listener, int) {
	t.Helper()
	for port := 5900; port < 5960; port++ {
		listener, err := listenLoopback(t.Context(), net.JoinHostPort("127.0.0.1", itoa(port)))
		if err == nil {
			return listener, port
		}
	}
	t.Skip("no free loopback VNC-range port")
	return nil, 0
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var digits []byte
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}

// echoVNC is a minimal stand-in at the system boundary: a real TCP listener that
// speaks the RFB banner and echoes data back prefixed with "echo:".
func echoVNC(t *testing.T, listener net.Listener) {
	t.Helper()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				if _, err := conn.Write([]byte("RFB 003.008\n")); err != nil {
					return
				}
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						if _, werr := conn.Write(append([]byte("echo:"), buf[:n]...)); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}(conn)
		}
	}()
}

func TestUserOpensRunnerDesktopStream(t *testing.T) {
	listener, port := bindVNC(t)
	defer func() { _ = listener.Close() }()
	echoVNC(t, listener)

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// Given a VNC server listening on the Runner loopback.
	stream, err := client.OpenStream(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close(ctx) }()

	// When the owner sends RFB bytes, the Runner VNC server answers.
	banner, err := stream.Recv(ctx)
	if err != nil || string(banner) != "RFB 003.008\n" {
		t.Fatalf("banner = %q, %v", banner, err)
	}
	if err := stream.Send(ctx, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := stream.Recv(ctx)
	if err != nil || string(got) != "echo:hello" {
		t.Fatalf("echo = %q, %v", got, err)
	}

	// Then ordinary Runner RPC calls still work while the stream is open.
	if err := client.WriteFile(ctx, "desktop.txt", []byte("ready")); err != nil {
		t.Fatal(err)
	}
	data, err := client.ReadFile(ctx, "desktop.txt")
	if err != nil || string(data) != "ready" {
		t.Fatalf("file through RPC = %q, %v", data, err)
	}

	if err := stream.Close(ctx); err != nil {
		t.Fatal(err)
	}
	// A closed stream stays closed.
	if _, err := stream.Recv(ctx); err == nil {
		t.Fatal("Recv after Close succeeded")
	}
}

func TestUserCannotStreamArbitraryLoopbackPorts(t *testing.T) {
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// Ports outside the VNC display range are refused by the Runner even when
	// something listens there.
	listener, err := listenLoopback(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port
	if port >= 5900 && port <= 5999 {
		t.Skip("ephemeral port landed in the VNC range")
	}
	if _, err := client.OpenStream(ctx, port); err == nil {
		t.Fatal("OpenStream to a non-VNC port succeeded")
	}
}

func TestUserSeesRunnerDesktopStatus(t *testing.T) {
	// Given nothing listening on the default VNC port.
	probeListener, err := listenLoopback(t.Context(), "127.0.0.1:5900")
	if err != nil {
		t.Skipf("port 5900 unavailable: %v", err)
	}
	_ = probeListener.Close()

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
		t.Fatalf("desktop reported running with nothing listening: %+v", status)
	}
	if status.Hint == "" {
		t.Fatal("no hint describing how to enable the desktop server")
	}
}

func TestUserSeesRunningDesktopAndTailRemoteLink(t *testing.T) {
	listener, err := listenLoopback(t.Context(), "127.0.0.1:5900")
	if err != nil {
		t.Skipf("port 5900 unavailable: %v", err)
	}
	defer func() { _ = listener.Close() }()
	echoVNC(t, listener)

	// Given a companion tailremote binary that reports a running desktop URL.
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'tailremote running at https://runner.example.ts.net:7443/'\n"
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
	if !status.Running || status.Port != 5900 {
		t.Fatalf("status = %+v, want running on 5900", status)
	}
	if !strings.Contains(status.TailRemoteURL, "https://runner.example.ts.net:7443") {
		t.Fatalf("tailRemoteUrl = %q", status.TailRemoteURL)
	}
}

func TestStreamEndsWhenRunnerGoesAway(t *testing.T) {
	listener, port := bindVNC(t)
	defer func() { _ = listener.Close() }()
	echoVNC(t, listener)

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	stream, err := client.OpenStream(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(ctx); err != nil {
		t.Fatal(err)
	}
	client.Close()
	if _, err := stream.Recv(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("Recv after disconnect = %v, want EOF", err)
	}
}

func TestUserSendsLargeDesktopBytesWithoutLoss(t *testing.T) {
	payload := make([]byte, 100<<10)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	listener, port := bindVNC(t)
	defer func() { _ = listener.Close() }()
	// Accept in a loop: the agent's connect-time probe also dials this port
	// and disconnects; only the real stream conn carries the payload.
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				buf := make([]byte, len(payload))
				if _, err := io.ReadFull(conn, buf); err != nil {
					return
				}
				_, _ = conn.Write(buf)
				time.Sleep(50 * time.Millisecond)
			}(conn)
		}
	}()

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	stream, err := client.OpenStream(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close(ctx) }()

	if err := stream.Send(ctx, payload); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for len(got) < len(payload) {
		chunk, err := stream.Recv(ctx)
		if err != nil {
			t.Fatalf("recv after %d bytes: %v", len(got), err)
		}
		got = append(got, chunk...)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("round trip mismatch: got %d bytes", len(got))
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
	if _, err := client.OpenStream(ctx, 5900); !errors.Is(err, outbound.ErrStreamUnsupported) {
		t.Fatalf("OpenStream error = %v, want ErrStreamUnsupported", err)
	}
}

func TestAgentItselfRefusesNonVNCPorts(t *testing.T) {
	raw := rawAgentConn(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	var none any
	err := raw.Call(ctx, outbound.MethodStreamOpen, outbound.StreamOpenParams{Tag: 77, Stream: 77, Port: 8001}, &none)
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
