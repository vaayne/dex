package app_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func TestUserComparesRunnerResources(t *testing.T) {
	t.Parallel()
	// Given an isolated service and a Machine without a Bot workspace.
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	m := enrollMachine(t, d)
	read := func(id string) map[string]any {
		t.Helper()
		var sample map[string]any
		d.must(t, http.MethodGet, "/api/settings/runners/"+id+"/resources", nil, &sample)
		return sample
	}
	// When the user opens Settings, each sample must come from its own host.
	local := read("local")
	if local["os"] != runtime.GOOS || local["arch"] != runtime.GOARCH || local["cores"] == nil {
		t.Fatalf("local = %v", local)
	}
	m.connect(d)
	sample := read(m.envID)
	if sample["generation"] == nil || sample["generation"] == local["generation"] || sample["diskTotal"] != nil {
		t.Fatalf("machine = %v", sample)
	}
	// Then the default volume appears only after the workspace root exists.
	if err := os.Mkdir(filepath.Join(m.state, "workspaces"), 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		if s := read(m.envID); s["diskTotal"] == nil || s["memoryTotal"] == nil {
			t.Fatalf("missing resources: %v", s)
		}
	}
	m.disconnect()
	m.waitOnline(d, false)
	d.must(t, http.MethodGet, "/api/settings/runners/"+m.envID+"/resources", nil, nil, http.StatusServiceUnavailable)
	m.connect(d)
	if read(m.envID)["generation"] == sample["generation"] {
		t.Fatal("reused a sample generation after reconnect")
	}
}

func TestUserBrowsesWithoutProbingOtherConnections(t *testing.T) {
	t.Parallel()
	// Given an old Agent and two connections that need explicit activation.
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	m := enrollMachine(t, d)
	ws, err := m.dial(d, m.token)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, ws), jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
		if req.Method == outbound.CapResources {
			t.Error("sent a resource request to an old Agent")
		}
		return nil, nil
	}))
	defer func() { _ = conn.Close() }()
	if err := conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	// When the registry reports the connection, the list must not advertise sampling.
	status := waitMachineGeneration(t, d, m.envID, "")
	if status.ReportsResources == nil || *status.ReportsResources {
		t.Fatal("old Agent advertises resources")
	}
	// Then even direct requests cannot run work on these targets.
	d.must(t, http.MethodGet, "/api/settings/runners/"+m.envID+"/resources", nil, nil, http.StatusServiceUnavailable)
	for kind, config := range map[string]map[string]string{"ssh": {"host": "example.invalid", "user": "dev"}, "e2b": {"apiUrl": "http://127.0.0.1:1"}} {
		var r apiRunner
		d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{"kind": kind, "config": config, "name": kind}, &r, http.StatusCreated)
		d.must(t, http.MethodGet, "/api/settings/runners/"+r.ID+"/resources", nil, nil, http.StatusNotFound)
	}
}

func TestUserReplacesMachineDuringResourceRead(t *testing.T) {
	t.Parallel()
	// Given a Machine with a resource reply in flight.
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	m := enrollMachine(t, d)
	ws, err := m.dial(d, m.token)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	started := make(chan struct{})
	release := make(chan struct{})
	old := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, ws), jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
		if req.Method == outbound.CapResources {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return api.RunnerResources{SampledAt: 1, OS: "linux", Arch: "amd64", Cores: 2}, nil
		}
		return nil, nil
	}))
	defer func() { _ = old.Close() }()
	if err := old.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Capabilities: []string{outbound.CapResources}}); err != nil {
		t.Fatal(err)
	}
	initial := waitMachineGeneration(t, d, m.envID, "")
	path := "/api/settings/runners/" + m.envID + "/resources"
	status := make(chan int, 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		res, err := d.srv.Client().Do(req)
		if err != nil {
			status <- 0
			return
		}
		defer res.Body.Close()
		status <- res.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("sample did not reach the first Agent")
	}
	// When the same enrollment connects again without an offline transition.
	m.connect(d)
	waitMachineGeneration(t, d, m.envID, *initial.Generation)
	close(release)
	// Then the old request cannot return counters for the new session.
	select {
	case code := <-status:
		if code != http.StatusServiceUnavailable {
			t.Fatalf("unexpected status: %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("resource read did not finish")
	}
	var fresh api.RunnerResources
	d.must(t, http.MethodGet, path, nil, &fresh)
	if fresh.SampledAt <= 1 {
		t.Fatal("received the old sample")
	}
}

func waitMachineGeneration(t *testing.T, d *dex, id, previous string) *api.RunnerStatus {
	t.Helper()
	var current *api.RunnerStatus
	eventually(t, "new machine generation", func() (bool, any) {
		var list api.RunnerList
		d.must(t, http.MethodGet, "/api/settings/runners", nil, &list)
		for _, r := range list.Runners {
			if r.Id == id && r.Runner != nil && r.Runner.Online && r.Runner.Generation != nil {
				current = r.Runner
				return *current.Generation != previous, *current.Generation
			}
		}
		return false, "offline"
	})
	return current
}
