package main

import (
	"encoding/json/v2"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/apps/native/internal/inapp"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/internal/cliproc"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == cliproc.CLIMCPBridge {
		main()
		return
	}
	nsgotest.Main(m)
}

func readShellState(t *testing.T, app *nsgotest.App, testID string) nativeShellState {
	t.Helper()
	mounted := app.FindMounted("id:" + testID)
	raw, _ := mounted.NativeProps["state"].(string)
	var state nativeShellState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatalf("invalid shell state %q: %v", raw, err)
	}
	return state
}

func TestUserOnPhoneCannotSaveAnHTTPAddress(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test uses a headless iPhone environment. The iOS smoke test uses native input.")
	}
	app := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS}))
	app.WaitFor("id:workspace-connect-shell", 10*time.Second)
	state := readShellState(t, app, "workspace-connect-shell")
	if state.Surface != "connect" || state.CanRetry {
		t.Fatalf("unexpected initial shell state: %+v", state)
	}
	app.Emit("id:workspace-connect-shell", "shellMessage", `{"op":"connect","address":"http://127.0.0.1:8787"}`)
	app.WaitUntil(5*time.Second, func() bool {
		return readShellState(t, app, "workspace-connect-shell").IsError
	})
	if app.Exists("id:dex-workspace") {
		t.Fatal("a phone must not open a cleartext origin")
	}
	if _, ok := app.Storage().GetItem(savedOriginKey); ok {
		t.Fatal("a phone must not save a cleartext origin")
	}
}

func TestUserChoosesAndForgetsLocalWorkspace(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test uses an isolated headless iPhone environment.")
	}
	var dir string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		dir = cx.DataDir()
		return root(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS}))
	app.WaitFor("id:workspace-connect-shell", 10*time.Second)
	if dir == "" {
		t.Fatal("test did not provide an app data directory")
	}
	config := inapp.Config{DataDir: filepath.Join(dir, "dex"), Version: "test", Mobile: true}
	inUse, err := inapp.Start(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inUse.Close() })

	app.Emit("id:workspace-connect-shell", "shellMessage", `{"op":"selectWorkspace","target":"local"}`)
	app.WaitUntil(15*time.Second, func() bool {
		s := readShellState(t, app, "workspace-connect-shell")
		return s.IsError && strings.Contains(s.StatusText, "workspace is already open in Dex")
	})
	if err := inUse.Close(); err != nil {
		t.Fatal(err)
	}
	app.Emit("id:workspace-connect-shell", "shellMessage", `{"op":"retry"}`)
	app.WaitFor("id:workspace-shell", 15*time.Second)
	if got, _ := app.Storage().GetItem(savedOriginKey); got != localWorkspaceTarget {
		t.Fatalf("saved workspace = %q, want local", got)
	}
	app.WaitFor("id:dex-workspace", 15*time.Second)
	app.Emit("id:dex-workspace", "failure", nil)
	app.WaitFor("id:workspace-connect-shell", 10*time.Second)
	app.Emit("id:workspace-connect-shell", "shellMessage", `{"op":"retry"}`)
	app.WaitFor("id:workspace-shell", 15*time.Second)

	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-shell", 10*time.Second)
	app.Emit("id:workspace-switcher-shell", "shellMessage", `{"op":"closeSwitcher"}`)
	app.WaitForGone("id:workspace-switcher-shell", 10*time.Second)
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-shell", 10*time.Second)
	app.Emit("id:workspace-switcher-shell", "shellMessage", `{"op":"forgetWorkspace","target":"local"}`)
	// Local workspace is never forgotten via remote-forget message.
	app.WaitFor("id:workspace-switcher-shell", 2*time.Second)
}

func TestShellStateNeverExposesStoredTokens(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("Headless test only.")
	}
	const secret = "dex-secret-token-value-for-test"
	srv := httptest.NewServer(startNativeDex(t, "server-expected-token").Handler())
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_ = cx.Secrets().Set(tokenAccount(srv.URL), secret)
		_ = cx.Storage().SetItem(savedOriginKey, srv.URL)
		return root(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}))
	app.WaitFor("id:workspace-connect-shell", 15*time.Second)
	app.WaitUntil(10*time.Second, func() bool {
		return readShellState(t, app, "workspace-connect-shell").NeedTokenTarget == srv.URL
	})
	raw, _ := app.FindMounted("id:workspace-connect-shell").NativeProps["state"].(string)
	if strings.Contains(raw, secret) {
		t.Fatalf("stored token leaked into shell state: %s", raw)
	}
}
