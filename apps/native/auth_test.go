package main

import (
	"encoding/json/v2"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/apps/native/internal/webview"
)

func emitShellMessage(t *testing.T, app *nsgotest.App, testID string, msg nativeShellMessage) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	app.Emit("id:"+testID, "shellMessage", string(raw))
}

func TestUserSignsInToAProtectedServerAndForgetsIt(t *testing.T) {
	t.Parallel()
	const token = "test-access-token"
	dex := httptest.NewServer(startNativeDex(t, token).Handler())
	t.Cleanup(dex.Close)
	var secrets core.Secrets
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		secrets = cx.Secrets()
		return root(cx)
	}, nsgotest.Storage(map[string]string{savedOriginKey: dex.URL}))
	app.WaitFor("id:workspace-connect-shell", 10*time.Second)
	app.WaitUntil(10*time.Second, func() bool {
		return readShellState(t, app, "workspace-connect-shell").NeedTokenTarget == dex.URL
	})
	emitShellMessage(t, app, "workspace-connect-shell", nativeShellMessage{Op: "connect", Address: dex.URL, Token: "wrong-token"})
	app.WaitUntil(10*time.Second, func() bool {
		s := readShellState(t, app, "workspace-connect-shell")
		return s.IsError && strings.Contains(s.StatusText, "The access token is not valid")
	})
	if got := readShellState(t, app, "workspace-connect-shell").DefaultAddress; got != dex.URL {
		t.Fatalf("address after rejected token = %q, want %q", got, dex.URL)
	}
	emitShellMessage(t, app, "workspace-connect-shell", nativeShellMessage{Op: "connect", Address: dex.URL, Token: token})
	app.WaitFor("id:workspace-shell", 10*time.Second)
	account := "token:" + dex.URL
	if got, ok, err := secrets.Get(account); err != nil || !ok || got != token {
		t.Fatalf("the verified token was not saved in Secrets: %v", err)
	}
	if _, ok := app.Storage().GetItem(account); ok {
		t.Fatal("the token was saved in plain storage")
	}
	if runtime.GOOS != "darwin" {
		return // This platform cannot clear the WebView site data.
	}
	const secondToken = "another-test-access-token"
	second := httptest.NewServer(startNativeDex(t, secondToken).Handler())
	// The test app still owns a stream when t.Cleanup starts.
	t.Cleanup(func() { second.CloseClientConnections(); second.Close() })
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-shell", 10*time.Second)
	emitShellMessage(t, app, "workspace-switcher-shell", nativeShellMessage{Op: "showAddServer", Show: true})
	emitShellMessage(t, app, "workspace-switcher-shell", nativeShellMessage{Op: "connect", Address: second.URL})
	app.WaitUntil(10*time.Second, func() bool {
		return readShellState(t, app, "workspace-switcher-shell").NeedTokenTarget == second.URL
	})
	emitShellMessage(t, app, "workspace-switcher-shell", nativeShellMessage{Op: "connect", Address: second.URL, Token: secondToken})
	app.WaitForGone("id:workspace-switcher-dialog", 10*time.Second)
	app.WaitFor("id:workspace-shell", 10*time.Second)
	// Switching workspaces preserves the previous workspace's saved token.
	if got, ok, err := secrets.Get(account); err != nil || !ok || got != token {
		t.Fatalf("switch deleted the previous origin's token: got %q, ok=%t, err=%v", got, ok, err)
	}
	secondAccount := tokenAccount(second.URL)
	if got, ok, err := secrets.Get(secondAccount); err != nil || !ok || got != secondToken {
		t.Fatalf("switch did not save the second port's token: %v", err)
	}
	// Switching back to the first workspace reuses its saved token without prompting.
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-shell", 10*time.Second)
	emitShellMessage(t, app, "workspace-switcher-shell", nativeShellMessage{Op: "selectWorkspace", Target: dex.URL})
	app.WaitForGone("id:workspace-switcher-dialog", 10*time.Second)
	if got, _ := app.Storage().GetItem(savedOriginKey); got != dex.URL {
		t.Fatalf("saved origin after switching back = %q, want %q", got, dex.URL)
	}
	// Forgetting an inactive workspace removes its saved token without leaving the active workspace.
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-shell", 10*time.Second)
	emitShellMessage(t, app, "workspace-switcher-shell", nativeShellMessage{Op: "forgetWorkspace", Target: second.URL})
	app.WaitUntil(10*time.Second, func() bool {
		return !slices.Contains(readShellState(t, app, "workspace-switcher-shell").SavedWorkspaces, second.URL)
	})
	if _, ok, err := secrets.Get(secondAccount); err != nil || ok {
		t.Fatalf("forgetting inactive workspace did not delete its token: %v", err)
	}
	app.Find("id:workspace-shell")
	// Forgetting the active workspace clears its selection and token.
	emitShellMessage(t, app, "workspace-switcher-shell", nativeShellMessage{Op: "forgetWorkspace", Target: dex.URL})
	app.WaitUntil(10*time.Second, func() bool {
		_, saved := app.Storage().GetItem(savedOriginKey)
		return !saved
	})
	if _, ok, err := secrets.Get(account); err != nil || ok {
		t.Fatalf("forget did not delete the token: %v", err)
	}
}
