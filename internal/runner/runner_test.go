package runner_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	durableenv "github.com/Pi-in-Go/PiG/durable/env"
	"github.com/Pi-in-Go/PiG/durable/env/node"
	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

// machineFixture is a Manager with one enrolled machine that a bot uses as its default.
type machineFixture struct {
	t     *testing.T
	mgr   *runner.Manager
	q     *sqlc.Queries
	url   string
	token string
	work  string
}

func newMachineFixture(t *testing.T) *machineFixture {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	now := time.Now().UnixMilli()
	if _, err := q.CreateRunner(t.Context(), sqlc.CreateRunnerParams{ID: "laptop", Name: "Laptop", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateBot(t.Context(), sqlc.CreateBotParams{ID: "coder", Name: "Coder", ThinkingLevel: "off", RunnerID: "laptop", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: t.TempDir(), Queries: q})
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
		if err != nil {
			return
		}
		_ = mgr.Runners().Accept(r.Context(), strings.TrimPrefix(r.URL.Path, "/"), token, c)
	}))
	t.Cleanup(server.Close)
	f := &machineFixture{t: t, mgr: mgr, q: q, url: "ws" + strings.TrimPrefix(server.URL, "http"), work: t.TempDir()}
	f.enroll()
	return f
}

// enroll pairs a new machine credential and returns it.
func (f *machineFixture) enroll() {
	f.t.Helper()
	code, err := f.mgr.Runners().IssueCode(f.t.Context(), "laptop")
	if err != nil {
		f.t.Fatal(err)
	}
	if f.token, err = f.mgr.Runners().Enroll(f.t.Context(), "laptop", code); err != nil {
		f.t.Fatal(err)
	}
}

// connect starts one machine session and waits until Dex reports it. The returned function
// drops the socket without a close handshake.
func (f *machineFixture) connect() func() {
	f.t.Helper()
	drop := f.connectAs("laptop", f.token)
	f.waitStatus("available")
	return drop
}

func (f *machineFixture) connectAs(id, token string) func() {
	header := http.Header{"Authorization": []string{"Bearer " + token}}
	socket, _, err := websocket.Dial(f.t.Context(), f.url+"/"+id, &websocket.DialOptions{HTTPHeader: header, Subprotocols: []string{outbound.Version}}) //nolint:bodyclose
	if err != nil {
		f.t.Fatal(err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = outbound.Serve(context.WithoutCancel(f.t.Context()), socket, node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: f.work}))
	}()
	drop := func() { _ = socket.CloseNow(); <-served }
	f.t.Cleanup(drop)
	deadline := time.Now().Add(10 * time.Second)
	for !f.mgr.Runners().Status(id).Online {
		if time.Now().After(deadline) {
			f.t.Fatal("offline", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return drop
}

func (f *machineFixture) waitStatus(want string) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for got := ""; got != want; got = f.mgr.Status(f.t.Context(), "coder", "") {
		if time.Now().After(deadline) {
			f.t.Fatalf("machine status %q, want %q", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *machineFixture) stamp() string {
	f.t.Helper()
	stamp, err := f.mgr.Stamp(f.t.Context(), "coder", "")
	if err != nil {
		f.t.Fatal(err)
	}
	return stamp
}

func run(ctx context.Context, h runner.Handle, command string) (string, error) {
	e, err := h.Env(ctx, h.Workspace(), nil)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	_, err = e.Exec(ctx, command, &durableenv.ShellExecOptions{OnOutput: func(_ context.Context, text string, _ durableenv.ShellOutputInfo) {
		out.WriteString(text)
	}})
	return out.String(), err
}

func TestUserFlushesDirectoryOnConnectedRunner(t *testing.T) {
	t.Parallel()
	// Given a connected machine with a directory and a regular file.
	f := newMachineFixture(t)
	f.connect()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h, err := f.mgr.Open(ctx, "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	remote, err := h.Env(ctx, f.work, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.work, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// When the caller flushes the directory, the machine succeeds.
	if err := remote.FlushDir(ctx, "."); err != nil {
		t.Fatalf("FlushDir(.) = %v, want nil", err)
	}

	// Then invalid paths return the corresponding machine error.
	for name, code := range map[string]durableenv.FileErrorCode{
		"file":    durableenv.FileErrorNotDirectory,
		"missing": durableenv.FileErrorNotFound,
	} {
		err := remote.FlushDir(ctx, name)
		wantPath := filepath.Join(f.work, name)
		if failure, ok := errors.AsType[*durableenv.FileError](err); !ok || failure.Code != code || failure.Path != wantPath {
			t.Errorf("FlushDir(%q) = %v, want FileError with code %q and path %q", name, err, code, wantPath)
		}
	}
}

func TestUserMachineReconnectKeepsTheBotLease(t *testing.T) {
	// Given a bot lease on a connected machine.
	f := newMachineFixture(t)
	drop := f.connect()
	h, err := f.mgr.Open(t.Context(), "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	before := h.Stamp()

	// When the machine loses its session, Dex reports it offline without a stale stamp.
	drop()
	f.waitStatus("offline")
	if f.stamp() != before {
		t.Fatal("a lost session changed the stamp")
	}
	// A call that starts while the machine is offline waits for the next session.
	result := make(chan error, 1)
	var out string
	go func() {
		var err error
		out, err = run(t.Context(), h, "printf again")
		result <- err
	}()
	f.connect()

	// Then the same lease runs the call on the new session, and the stamp stays the same.
	select {
	case err := <-result:
		if err != nil || out != "again" {
			t.Fatalf("call across the reconnect: %q, %v", out, err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the call did not use the new session")
	}
	if f.stamp() != before || h.Stamp() != before {
		t.Fatal("a reconnect changed the stamp")
	}
}

func TestUserMachineReconnectLogsRejectedWorkspace(t *testing.T) {
	// Given a Bot lease on the original workspace.
	f := newMachineFixture(t)
	drop := f.connect()
	h, err := f.mgr.Open(t.Context(), "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	original := f.work

	// When the same machine reconnects with a different workspace.
	drop()
	f.waitStatus("offline")
	f.work = t.TempDir()
	f.connect()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	_, err = run(t.Context(), h, "private-command")
	slog.SetDefault(old)
	if !errors.Is(err, runner.ErrUnavailable) {
		t.Fatalf("call after workspace changed: %v", err)
	}

	// Then the trace reports a correlated failure without a send or private data.
	raw := logs.String()
	if strings.Contains(raw, original) || strings.Contains(raw, f.work) || strings.Contains(raw, "private-command") {
		t.Fatal("Runner trace contains private data")
	}
	var waitID string
	finished := false
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != "runner RPC" || record["environment"] != "laptop" || record["method"] != outbound.MethodExec {
			continue
		}
		switch record["phase"] {
		case "connection_wait":
			waitID, _ = record["call_id"].(string)
		case "finished":
			if waitID == "" || record["call_id"] != waitID || record["result"] != "failed" || record["reason"] != "workspace_mismatch" || record["elapsed"] == nil || record["sent"] != false {
				t.Fatalf("invalid terminal event: %v", record)
			}
			finished = true
		case "sent", "remote_started":
			t.Fatalf("rejected call reached dispatch: %v", record)
		}
	}
	if !finished {
		t.Fatal("missing terminal event for rejected workspace")
	}
}

func TestUserMachineReconnectReplacesAHalfOpenSession(t *testing.T) {
	// Given a lease that runs a long command on a session that Dex still holds.
	f := newMachineFixture(t)
	f.connect()
	h, err := f.mgr.Open(t.Context(), "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := run(t.Context(), h, "touch started; sleep 60"); result <- err }()
	started := filepath.Join(h.Workspace(), "started")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the long command did not start")
		}
	}

	// When the machine connects again with its token before Dex sees the first session end.
	f.connect()

	// Then the new session replaces the first one at once, the dispatched command reports an
	// unknown result instead of a replay, and the lease runs new work on the new session.
	select {
	case err := <-result:
		if !errors.Is(err, outbound.ErrUnknown) {
			t.Fatalf("dispatched command after the replacement: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first session stayed open after the machine connected again")
	}
	if out, err := run(t.Context(), h, "printf new"); err != nil || out != "new" {
		t.Fatalf("call on the new session: %q, %v", out, err)
	}
}

func TestUserMachineRevokeAndNewEnrollmentEndTheLease(t *testing.T) {
	// Given a bot lease on a connected machine.
	f := newMachineFixture(t)
	f.connect()
	h, err := f.mgr.Open(t.Context(), "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	before := h.Stamp()

	// When the user revokes the machine.
	if err := f.mgr.Runners().Revoke(t.Context(), "laptop"); err != nil {
		t.Fatal(err)
	}

	// Then the stamp changes, and the lease fails at once without the reconnect wait.
	revoked := f.stamp()
	if revoked == before {
		t.Fatal("a revoke kept the stamp")
	}
	start := time.Now()
	if _, err := run(t.Context(), h, "true"); !errors.Is(err, runner.ErrUnavailable) || time.Since(start) > 2*time.Second {
		t.Fatalf("call on a revoked lease after %s: %v", time.Since(start), err)
	}

	// When the machine enrolls again and connects with the new token.
	f.enroll()
	f.connect()

	// Then the stamp changes again, the old lease stays unusable, and a new lease works.
	if now := f.stamp(); now == before || now == revoked {
		t.Fatal("a new enrollment reused an earlier stamp")
	}
	if _, err := run(t.Context(), h, "true"); !errors.Is(err, runner.ErrUnavailable) {
		t.Fatalf("old lease on the new enrollment: %v", err)
	}
	fresh, err := f.mgr.Open(t.Context(), "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run(t.Context(), fresh, "printf fresh"); err != nil || out != "fresh" {
		t.Fatalf("new lease: %q, %v", out, err)
	}
}

func TestUserMachineRevokeEndsAWaitingCall(t *testing.T) {
	// Given a lease on an offline machine and a call that waits for the machine.
	f := newMachineFixture(t)
	drop := f.connect()
	h, err := f.mgr.Open(t.Context(), "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	drop()
	f.waitStatus("offline")
	result := make(chan error, 1)
	go func() { _, err := run(t.Context(), h, "true"); result <- err }()
	time.Sleep(100 * time.Millisecond)

	// When the user revokes the machine during the wait.
	start := time.Now()
	if err := f.mgr.Runners().Revoke(t.Context(), "laptop"); err != nil {
		t.Fatal(err)
	}

	// Then the call fails at once instead of at the end of the reconnect wait.
	select {
	case err := <-result:
		if !errors.Is(err, runner.ErrUnavailable) || errors.Is(err, outbound.ErrOffline) {
			t.Fatalf("waiting call after the revoke: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting call did not end within 2 s of the revoke")
	}
	t.Logf("artifact: the waiting call ended %s after the revoke", time.Since(start))
}

func TestUserChoosesMachineTransport(t *testing.T) {
	t.Parallel()
	// Given an outbound machine.
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: t.TempDir()})
	t.Cleanup(func() { _ = mgr.Close(t.Context()) })
	// When the operator selects a transport, preserve it or reject the choice.
	for _, s := range []string{"{}", `{"transport":"tailcat"}`, `{"transport":"other"}`} {
		got, err := mgr.Normalize(runner.Spec{Kind: runner.KindRunner, Config: s})
		// Then only the default and Tailcat are valid.
		if strings.Contains(s, "other") {
			if !errors.Is(err, runner.ErrInvalidConfig) {
				t.Error("accepted unknown transport")
			}
		} else if err != nil || got != s {
			t.Errorf("config %s returned %s, %v", s, got, err)
		}
	}
}

func TestPreviewLifetime(t *testing.T) {
	for _, action := range []string{"stop", "disconnect", "replace", "revoke"} {
		t.Run(action, func(t *testing.T) {
			f := newMachineFixture(t)
			drop := f.connect()
			rt := f.mgr.Runners()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			f.connectTarget()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/half" {
					conn, buf, err := http.NewResponseController(w).Hijack()
					if err != nil {
						return
					}
					defer func() { _ = conn.Close() }()
					_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
					if _, err := io.Copy(io.Discard, buf); err == nil {
						_, _ = io.WriteString(conn, "ok")
						<-ctx.Done()
					}
					return
				}
				s, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = s.CloseNow() }()
				_ = s.Write(ctx, websocket.MessageText, []byte("ready"))
				_, _, _ = s.Read(ctx)
			}))
			defer server.Close()
			port := server.Listener.Addr().(*net.TCPAddr).Port
			for _, bad := range []int{0, -1, 65536} {
				if _, err := rt.CreatePreview(ctx, "laptop", "target", bad); err == nil {
					t.Fatal("accepted invalid port")
				}
			}
			p, err := rt.CreatePreview(ctx, "laptop", "target", port)
			if err != nil {
				t.Fatal(err)
			}
			if p.LocalPort == port {
				t.Fatal("used busy port")
			}
			if _, err := rt.CreatePreview(ctx, "target", "laptop", p.LocalPort); err == nil {
				t.Fatal("chained preview")
			}
			addr := "127.0.0.1:" + strconv.Itoa(p.LocalPort)
			ws, _, err := websocket.Dial(ctx, "ws://"+addr, nil) //nolint:bodyclose
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ws.CloseNow() }()
			if _, msg, err := ws.Read(ctx); err != nil || string(msg) != "ready" {
				t.Fatalf("missing greeting: %s %v", msg, err)
			}
			half := sendHalfRequest(t, addr, "GET /half HTTP/1.1\r\nHost: localhost\r\n\r\n")
			defer func() { _ = half.Close() }()
			var ready [2]byte
			if _, err := io.ReadFull(half, ready[:]); err != nil || string(ready[:]) != "ok" {
				t.Fatalf("half-open stream: %v", err)
			}
			client, err := rt.Connection(ctx, "target")
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Call(ctx, outbound.MethodStat, &outbound.PathParams{Path: f.work}, nil); err != nil {
				t.Fatal(err)
			}
			if action == "stop" {
				f.rejectThirdMachine(ctx, p.ID, port)
			}
			switch action {
			case "stop":
				rt.StopPreview(ctx, p.ID)
			case "disconnect":
				drop()
			case "replace":
				f.connect()
			case "revoke":
				if err := rt.Revoke(ctx, "laptop"); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("connection remained open: %v", err)
			}
			if _, err := half.Read(ready[:]); !errors.Is(err, io.EOF) {
				t.Fatalf("half-open stream not closed: %v", err)
			}
			for len(rt.Previews()) != 0 {
				if ctx.Err() != nil {
					t.Fatal("preview not removed")
				}
				time.Sleep(5 * time.Millisecond)
			}
			ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", addr)
			if err != nil {
				t.Fatal(err)
			}
			_ = ln.Close()
			if !rt.Status("target").Online {
				t.Fatal("target session lost")
			}
		})
	}
}

type legacyMachine struct{}

func (legacyMachine) Handle(context.Context, *jsonrpc2.Conn, *jsonrpc2.Request) {}

func (f *machineFixture) rejectThirdMachine(ctx context.Context, id string, port int) {
	t := f.t
	rt := f.mgr.Runners()
	if _, err := f.q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: "legacy", Name: "Legacy", Kind: "runner", Config: "{}"}); err != nil {
		t.Fatal(err)
	}
	code, err := rt.IssueCode(ctx, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	token, err := rt.Enroll(ctx, "legacy", code)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := websocket.Dial(ctx, f.url+"/legacy", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}, Subprotocols: []string{outbound.Version}}) //nolint:bodyclose
	if err != nil {
		t.Fatal(err)
	}
	c := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, s), legacyMachine{})
	defer c.Close()
	if err := c.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Capabilities: []string{"loopback-preview"}}); err != nil {
		t.Fatal(err)
	}
	for !rt.Status("legacy").Online {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := rt.CreatePreview(ctx, "laptop", "legacy", port); err == nil || !strings.Contains(err.Error(), "upgrade") {
		t.Fatalf("old agent: %v", err)
	}
	frame := map[string]any{"ID": id, "Stream": uuid.NewV4().String(), "Op": "open"}
	if err := c.Call(ctx, outbound.CapPreview, frame, nil); err == nil || ctx.Err() != nil {
		t.Fatalf("third machine: %v", err)
	}
}

func (f *machineFixture) connectTarget() {
	t := f.t
	ctx := t.Context()
	rt := f.mgr.Runners()
	if _, err := f.q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: "target", Name: "Target", Kind: "runner", Config: "{}"}); err != nil {
		t.Fatal(err)
	}
	code, err := rt.IssueCode(ctx, "target")
	if err != nil {
		t.Fatal(err)
	}
	token, err := rt.Enroll(ctx, "target", code)
	if err != nil {
		t.Fatal(err)
	}
	f.connectAs("target", token)
}

func TestPreviewOrder(t *testing.T) {
	f := newMachineFixture(t)
	f.connect()
	f.connectTarget()
	rt := f.mgr.Runners()
	for _, port := range []int{5173, 3000, 5173} {
		p, err := rt.CreatePreview(t.Context(), "laptop", "target", port)
		if err != nil {
			t.Fatal(err)
		}
		defer rt.StopPreview(t.Context(), p.ID)
	}
	first := rt.Previews()
	if len(first) != 3 || first[0].Port != 3000 || first[1].LocalPort >= first[2].LocalPort {
		t.Fatalf("unexpected order: %v", first)
	}
	for range 64 {
		if !slices.Equal(first, rt.Previews()) {
			t.Fatal("preview order changed between polls")
		}
	}
}

func TestPreviewHalfClose(t *testing.T) {
	f := newMachineFixture(t)
	f.connect()
	f.connectTarget()
	rt := f.mgr.Runners()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	const request = "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
	response := "HTTP/1.1 200 OK\r\nContent-Length: 65536\r\n\r\n" + strings.Repeat("x", 65536)
	go func() {
		for {
			c, err := ln.AcceptTCP()
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			if data, err := io.ReadAll(c); err == nil && string(data) == request {
				_, _ = io.WriteString(c, response)
			}
			_ = c.Close()
		}
	}()
	check := func(t *testing.T, addr string) {
		t.Helper()
		c := sendHalfRequest(t, addr, request)
		defer func() { _ = c.Close() }()
		got, err := io.ReadAll(c)
		if err != nil || string(got) != response {
			t.Fatalf("%s: received %d of %d bytes after CloseWrite: %v", addr, len(got), len(response), err)
		}
	}
	check(t, ln.Addr().String())
	t.Log("direct response complete")
	addr, _ := ln.Addr().(*net.TCPAddr)
	p, err := rt.CreatePreview(t.Context(), "laptop", "target", addr.Port)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.StopPreview(t.Context(), p.ID)
	for range 5 {
		t.Run("batch", func(t *testing.T) {
			for range 8 {
				t.Run("request", func(t *testing.T) {
					t.Parallel()
					check(t, "127.0.0.1:"+strconv.Itoa(p.LocalPort))
				})
			}
		})
	}
}

func sendHalfRequest(t *testing.T, addr, request string) net.Conn {
	t.Helper()
	c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		_ = c.Close()
		t.Fatal("expected TCP")
	}
	if err := tcp.CloseWrite(); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return c
}
