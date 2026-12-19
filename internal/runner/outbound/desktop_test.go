package outbound_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if !status.Running {
		t.Fatal("expected TailRemote")
	}
	if !strings.Contains(status.TailRemoteURL, "https://runner.example.ts.net:7443") {
		t.Fatal("unexpected Viewer URL")
	}
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if status.Hostname != hostname {
		t.Fatalf("desktop hostname = %q, want this machine %q", status.Hostname, hostname)
	}
}

func TestUserDesktopStatusDropsUnusableRunnerHostname(t *testing.T) {
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), wireHandler(func(callCtx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
			if req.Method != outbound.MethodDesktopStatus {
				return
			}
			status := outbound.Desktop{Supported: true, Running: true, Hostname: "bad\nhost name", TailRemoteURL: "https://runner.example.ts.net:7443/"}
			_ = conn.Reply(callCtx, req.ID, &status)
		}))
		defer func() { _ = conn.Close() }()
		_ = conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Capabilities: []string{outbound.CapDesktopStatus}})
		<-conn.DisconnectNotify()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Hostname != "" {
		t.Fatalf("unusable hostname reached the server: %q", status.Hostname)
	}
	if !status.Running || status.TailRemoteURL == "" {
		t.Fatalf("valid desktop fields lost with the bad hostname: %+v", status)
	}
}

type discardStreamHandler struct{}

func (discardStreamHandler) Handle(_ context.Context, _ *jsonrpc2.Conn, _ *jsonrpc2.Request) {}

func TestUserGetsUpgradeHintFromOldAgentWithoutTailRemote(t *testing.T) {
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
