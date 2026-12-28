package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/mcptest"
)

func TestUserMCPDisconnectDuringLoadingKeepsFailedStatus(t *testing.T) {
	t.Parallel()
	if role := os.Getenv("DEX_LOADING_MCP_CHILD"); role != "" {
		dir := os.Getenv("MCP_DIR")
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		t.Cleanup(cancel)
		var disconnecting atomic.Bool
		disconnectedDone := make(chan struct{})
		if role == "later" {
			extensionFile(t, filepath.Join(dir, "connecting"), "")
			if err := waitMCPLoadingFile(ctx, filepath.Join(dir, "release")); err != nil {
				t.Fatal(err)
			}
		} else {
			go func() {
				defer close(disconnectedDone)
				if err := waitMCPLoadingFile(ctx, filepath.Join(dir, "disconnect")); err != nil {
					os.Exit(8)
				}
				// Mark disconnecting before closing stdout so stdin EOF cannot exit
				// the process before the disconnected marker file is written.
				disconnecting.Store(true)
				// Closing stdout gives the real client EOF while the later server waits.
				_ = os.Stdout.Close()
				if err := os.WriteFile(filepath.Join(dir, "disconnected"), nil, 0600); err != nil {
					os.Exit(9)
				}
				os.Exit(0)
			}()
		}
		if err := (&mcptest.Server{Dir: dir}).ServeStdio(os.Stdin, os.Stdout); err != nil {
			t.Fatal(err)
		}
		if disconnecting.Load() {
			<-disconnectedDone
		}
		cancel()
		os.Exit(0)
	}

	// Given two real stdio servers and later disabled and invalid entries.
	home, data := t.TempDir(), t.TempDir()
	dir := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "agents", "a", "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	store := testMCPStore(t, data)
	for _, role := range []string{"early", "later"} {
		name := "a_early"
		if role == "later" {
			name = "b_later"
		}
		testSetMCP(t, store, "", name, serverConfig{
			Command: binary,
			Args:    []string{"-test.run=^TestUserMCPDisconnectDuringLoadingKeepsFailedStatus$"},
			// The transport waits for process exit; do not delay it under -race.
			Env: map[string]string{"DEX_LOADING_MCP_CHILD": role, "MCP_DIR": dir, "GORACE": "atexit_sleep_ms=0"},
		})
	}
	testSetMCP(t, store, "", "c_disabled", serverConfig{Disabled: true})
	testSetMCP(t, store, "", "d_invalid", serverConfig{Command: filepath.Join(dir, "missing-command")})
	bots := coreEngine(t, Config{DataDir: data, Home: home, MCPServers: store})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// When the early server disconnects while the later server is still connecting.
	coordinated := make(chan error, 1)
	go func() {
		defer func() {
			// Release the child even if coordination fails; Reload still has its deadline.
			_ = os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
		}()
		if err := waitMCPLoadingFile(ctx, filepath.Join(dir, "connecting")); err != nil {
			coordinated <- err
			return
		}
		if err := os.WriteFile(filepath.Join(dir, "disconnect"), nil, 0600); err != nil {
			coordinated <- err
			return
		}
		coordinated <- waitMCPLoadingFile(ctx, filepath.Join(dir, "disconnected"))
	}()
	err = bots.Reload(ctx, "a")
	if coordinationErr := <-coordinated; coordinationErr != nil {
		t.Fatal(coordinationErr)
	}
	if err != nil {
		t.Fatal(err)
	}

	// Then status queries retain the failure and the later server's tools still work.
	for {
		info, err := bots.Extensions(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		if len(info.Servers) != 4 {
			t.Fatalf("server statuses: %#v", info.Servers)
		}
		if info.Servers[0].State == "failed" {
			for i, want := range []struct{ name, state string }{{"a_early", "failed"}, {"b_later", "connected"}, {"c_disabled", "disabled"}, {"d_invalid", "failed"}} {
				if got := info.Servers[i]; got.Name != want.name || got.State != want.state {
					t.Fatalf("server %d: %#v, want %s %s", i, got, want.name, want.state)
				}
			}
			if !strings.Contains(info.Servers[0].Error, "closed the connection") {
				t.Fatalf("disconnect error: %q", info.Servers[0].Error)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("disconnect status was lost: %#v", info.Servers)
		case <-time.After(5 * time.Millisecond):
		}
	}
	ref := coreCreate(t, bots, "a", coreOptions("tool"))
	outcome := coreWait(t, coreSubmit(t, bots, ref, "append", `mcp__b_later__append {"text":"loaded after disconnect"}`, "tool"))
	if outcome.Status != "done" || !strings.Contains(outcome.Answer, "appended 1") {
		t.Fatalf("later server tool: %+v", outcome)
	}
	artifact := filepath.Join(dir, "notes.txt")
	raw, err := os.ReadFile(artifact)
	if err != nil || string(raw) != "loaded after disconnect\n" {
		t.Fatalf("later server artifact: %q %v", raw, err)
	}
	t.Logf("artifact: %s; content: %q", artifact, raw)
}

func waitMCPLoadingFile(ctx context.Context, path string) error {
	for {
		_, err := os.Stat(path)
		if err == nil {
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for %s: %w (last observation: %w)", path, context.Cause(ctx), err)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestUserCancelledMCPReloadReleasesBot(t *testing.T) {
	t.Parallel()
	// Given an HTTP server that accepts initialize but never acknowledges the notification.
	entered, release := make(chan struct{}, 2), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var msg struct {
			Method string `json:"method"`
			ID     int    `json:"id"`
		}
		if err := json.UnmarshalRead(r.Body, &msg); err != nil {
			t.Error(err)
			return
		}
		switch msg.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"slow","version":"1"}}}`, msg.ID)
		case "notifications/initialized":
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer server.Close()
	defer close(release)
	dir := t.TempDir()
	store := testMCPStore(t, dir)
	bots := coreEngine(t, Config{DataDir: dir, MCPServers: store})
	ref := coreCreate(t, bots, "alpha", coreOptions("echo"))
	testSetMCP(t, store, "alpha", "slow", serverConfig{Type: "http", URL: server.URL})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bots.Reload(ctx, "alpha") }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("reload missed initialization: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("initialize did not arrive")
	}
	// When the caller cancels during the stalled notification.
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("reload: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled reload still owns the bot")
	}
	// Then another reload can publish the Bot even with multiple stalled servers.
	testSetMCP(t, store, "alpha", "slow2", serverConfig{Type: "http", URL: server.URL})
	retry, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	if err := bots.Reload(retry, "alpha"); err != nil {
		t.Fatalf("reload with slow servers: %v", err)
	}
	info, err := bots.Extensions(t.Context(), "alpha")
	if err != nil || len(info.Servers) != 2 || info.Servers[0].State != "failed" || info.Servers[1].State != "failed" {
		t.Fatalf("MCP status: %+v %v", info.Servers, err)
	}
	sub := coreSubmit(t, bots, ref, "after-reload", "hello", "echo")
	if out, err := sub.Wait(t.Context()); err != nil || out.Status != "done" {
		t.Fatalf("after reload: %+v %v", out, err)
	}
}
