package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/coder/websocket"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

func newCLIRunner(t *testing.T) *runner.Manager {
	t.Helper()
	return newCLIRunnerWithPath(t, "")
}

func newCLIRunnerWithPath(t *testing.T, loginPath string) *runner.Manager {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	now := time.Now().UnixMilli()
	if _, err := q.CreateRunner(t.Context(), sqlc.CreateRunnerParams{
		ID: "remote", Name: "Remote", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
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
		_ = mgr.Runners().Accept(r.Context(), "remote", token, c)
	}))
	t.Cleanup(server.Close)
	code, err := mgr.Runners().IssueCode(t.Context(), "remote")
	if err != nil {
		t.Fatal(err)
	}
	token, err := mgr.Runners().Enroll(t.Context(), "remote", code)
	if err != nil {
		t.Fatal(err)
	}
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	header := http.Header{"Authorization": []string{"Bearer " + token}}
	socket, _, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: header, Subprotocols: []string{outbound.Version}}) //nolint:bodyclose
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = outbound.ServeWithInfo(context.WithoutCancel(t.Context()), socket, node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: work}), outbound.Ready{CLIHostKey: "remote-host"}, loginPath)
	}()
	t.Cleanup(func() {
		_ = socket.CloseNow()
		<-served
	})
	if _, err := mgr.Runners().WaitConnection(t.Context(), "remote"); err != nil {
		t.Fatal(err)
	}

	return mgr
}
