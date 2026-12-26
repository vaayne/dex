package main

import (
	"context"
	"crypto/sha256"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/internal/durable/env"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const idleUpdateTestDelay = time.Second

func TestUserRunnerRetriesSelfUpdateOnTheSameConnection(t *testing.T) {
	if state := os.Getenv("DEX_TEST_IDLE_UPDATE_STATE"); state != "" {
		buildVersion = "v1.0.0"
		t.Fatalf("agent returned instead of re-execing: %v", runWithUpdateDelay(t.Context(), state, false, idleUpdateTestDelay))
	}
	// Close the only writer before parallel forks can inherit it and cause ETXTBSY on Linux.
	binary := copyIdleUpdateAgent(t)
	t.Parallel()
	archives := map[string][]byte{
		"v1.0.0": buildAgentArchive(t, "v1.0.0"),
		"v2.0.0": buildAgentArchive(t, "v2.0.0"),
	}
	for _, scenario := range []string{"idle", "busy", "resource polling", "download interrupted", "disconnect", "same version"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			testIdleUpdate(t, scenario, binary, archives)
		})
	}
}

func copyIdleUpdateAgent(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "dex-agent")
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(exe, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("copy agent: %v, %v", copyErr, closeErr)
	}
	return exe
}

func testIdleUpdate(t *testing.T, scenario, binary string, archives map[string][]byte) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	state := t.TempDir()
	token := "machine-token-idle-update"
	target := "v2.0.0"
	if scenario == "same version" {
		target = "v1.0.0"
	}
	archive := archives[target]
	archiveName := fmt.Sprintf("dex-agent_%s_%s_%s.tar.gz", target, runtime.GOOS, runtime.GOARCH)
	checksums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), archiveName)

	// Given one failed asset fetch followed by a compatible connection.
	var checks, dials, downloads atomic.Int32
	ready := make(chan *outbound.Client, 1)
	firstCheck := make(chan struct{})
	retry := make(chan struct{})
	resume := make(chan struct{})
	interrupted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/machine/env-1/connect":
			dials.Add(1)
			w.Header().Set("X-Dex-Version", target)
			socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
			if err != nil {
				t.Error(err)
				return
			}
			client, err := outbound.Connect(ctx, socket, "env-1")
			if err != nil {
				return // The first socket closes before the initial update.
			}
			defer client.Close()
			select {
			case ready <- client:
			case <-ctx.Done():
			}
			select {
			case <-client.Done():
			case <-ctx.Done():
			}
		case "/machine/env-1/release/checksums.txt":
			attempt := checks.Add(1)
			if attempt == 1 {
				close(firstCheck)
			}
			if attempt == 1 || (scenario == "idle" && attempt == 2) {
				http.Error(w, "release temporarily unavailable", http.StatusBadGateway)
				return
			}
			_, _ = io.WriteString(w, checksums)
		case "/machine/env-1/release/" + archiveName:
			if downloads.Add(1) == 1 {
				close(retry)
				if scenario == "resource polling" {
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				}
				if scenario == "download interrupted" || scenario == "disconnect" {
					<-r.Context().Done()
					close(interrupted)
					return
				}
			}
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg, err := json.Marshal(device{Origin: server.URL, RunnerID: "env-1", Token: token})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "device.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	// The updater replaces this directory entry by rename. Each scenario keeps its own backup.
	exe := filepath.Join(state, "dex-agent")
	if err := os.Link(binary, exe); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestUserRunnerRetriesSelfUpdateOnTheSameConnection$") //nolint:gosec // Re-run the test binary.
	cmd.Env = append(os.Environ(), "HOME="+state, "DEX_TEST_IDLE_UPDATE_STATE="+state)
	var output []byte
	var runErr error
	done := make(chan struct{})
	go func() {
		output, runErr = cmd.CombinedOutput()
		close(done)
	}()
	defer func() {
		stop()
		<-done
		if t.Failed() {
			t.Logf("agent exit: %v, connections: %d, checks: %d, downloads: %d\n%s", runErr, dials.Load(), checks.Load(), downloads.Load(), output)
		}
	}()

	var client *outbound.Client
	select {
	case client = <-ready:
	case <-done:
		t.Fatal("agent exited before the compatible connection")
	case <-ctx.Done():
		t.Fatalf("waiting for compatible connection: %v", ctx.Err())
	}
	initialChecks := int32(1)
	if scenario == "same version" {
		initialChecks = 0
	}
	if got := checks.Load(); got != initialChecks {
		t.Fatalf("initial asset requests = %d, want %d", got, initialChecks)
	}

	// When work keeps the runner busy, or arrives during the retry, it gets a reply.
	exercise := func() {
		if code, err := client.Exec(ctx, "true", outbound.ExecParams{}, nil); err != nil || code != 0 {
			t.Fatalf("runner call = %d, %v", code, err)
		}
	}
	switch scenario {
	case "busy":
		started := make(chan struct{}, 1)
		finished := make(chan error, 1)
		go func() {
			_, err := client.Exec(ctx, "printf 'ready\\n'; while [ ! -e release ]; do sleep .05; done", outbound.ExecParams{}, func(string, env.ShellStream) {
				started <- struct{}{}
			})
			finished <- err
		}()
		awaitIdleUpdate(ctx, t, started, "busy RPC start")
		select {
		case <-retry:
			t.Fatal("runner requested archive while busy")
		case <-time.After(2 * idleUpdateTestDelay):
		}
		if got := checks.Load(); got != 1 {
			t.Fatalf("runner made %d checksum requests while busy, want only the initial request", got)
		}
		if err := client.WriteFile(ctx, "release", nil); err != nil {
			t.Fatal(err)
		}
		if err := awaitIdleUpdate(ctx, t, finished, "busy RPC reply"); err != nil {
			t.Fatal(err)
		}
	case "resource polling":
		awaitIdleUpdate(ctx, t, retry, "idle update download")
		// Hold the download across two polls. Neither should preempt the update.
		for range 2 {
			if err := client.Call(ctx, outbound.CapResources, &outbound.Identity{}, nil); err == nil {
				t.Error("resource poll admitted during update")
			}
		}
		close(resume)
	case "download interrupted":
		awaitIdleUpdate(ctx, t, retry, "idle update download")
		exercise()
		awaitIdleUpdate(ctx, t, interrupted, "download cancellation")
	case "disconnect":
		awaitIdleUpdate(ctx, t, retry, "idle update download")
		client.Close()
		awaitIdleUpdate(ctx, t, interrupted, "download cancellation on disconnect")
	case "same version":
		select {
		case <-firstCheck:
			t.Fatal("matching runner requested release assets")
		case <-time.After(2 * idleUpdateTestDelay):
		}
		exercise()
		if checks.Load() != 0 || dials.Load() != 1 {
			t.Fatal("matching runner should serve without making release requests or reconnecting")
		}
		return
	default:
		exercise()
	}

	// Then the agent re-execs when the update is ready.
	select {
	case <-done:
		failures := 1
		if scenario == "idle" {
			failures = 2
		}
		logs := string(output)
		if runErr != nil || !strings.HasSuffix(logs, "dex-agent "+target+"\n") ||
			strings.Count(logs, "502 Bad Gateway") != failures || strings.Count(logs, "next attempt at ") != failures {
			t.Fatal("agent did not recover from HTTP 502 and re-exec")
		}
	case <-ctx.Done():
		t.Fatalf("runner served compatibility connection but did not re-exec after backoff (asset checks: %d)", checks.Load())
	}
	if scenario == "resource polling" && downloads.Load() != 1 {
		t.Fatalf("archive downloads = %d, want 1", downloads.Load())
	}
	wantDials := int32(2)
	if scenario == "disconnect" {
		wantDials++
	}
	if got := dials.Load(); got != wantDials {
		t.Fatalf("update needed %d connections, want %d", got, wantDials)
	}
	if _, err := os.Stat(exe + ".previous"); err != nil {
		t.Fatalf("previous executable: %v", err)
	}
	stages, err := filepath.Glob(filepath.Join(state, ".dex-update-*"))
	if err != nil || len(stages) != 0 {
		t.Fatalf("temporary updates: %v, %v", stages, err)
	}
}

func awaitIdleUpdate[T any](ctx context.Context, t *testing.T, ch <-chan T, operation string) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s: %v", operation, ctx.Err())
		var zero T
		return zero
	}
}
