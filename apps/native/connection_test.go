package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/apps/native/internal/inapp"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/internal/cliproc"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == cliproc.CLIMCPBridge {
		main()
		return
	}
	nsgotest.Main(m)
}

func TestUserOnPhoneCannotSaveAnHTTPAddress(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test uses a headless iPhone environment. The iOS smoke test uses native input.")
	}
	app := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS}))
	app.Find("role:button Connect")
	if app.Exists("role:button Retry") {
		t.Fatal("first launch on a phone must not try a default server")
	}

	app.Type("id:server-address", "http://127.0.0.1:8787")
	app.Press("role:button Connect")
	app.Find("text:Enter a server address with no sign-in details")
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
	app.Find("role:button Connect")
	if dir == "" {
		t.Fatal("test did not provide an app data directory")
	}
	// A workspace already in use must not be opened by this app.
	config := inapp.Config{DataDir: filepath.Join(dir, "dex"), Version: "test", Mobile: true}
	inUse, err := inapp.Start(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inUse.Close() })
	app.Press("role:button Open Local Workspace")
	app.WaitFor("text:Could not start the local workspace: workspace is already open in Dex", 15*time.Second)
	if err := inUse.Close(); err != nil {
		t.Fatal(err)
	}
	app.Press("role:button Retry")
	app.WaitFor("id:workspace-shell", 15*time.Second)
	if got, _ := app.Storage().GetItem(savedOriginKey); got != localWorkspaceTarget {
		t.Fatalf("saved workspace = %q, want local", got)
	}
	if len(app.QueryMounted("id:tab-bar")) != 0 {
		readyNavigation(t, app)
		app.SelectTab("id:tab-bar", 1)
		embeddedRoute(app, "/board")
	}
	app.WaitFor("id:dex-workspace", 15*time.Second)
	app.Emit("id:dex-workspace", "failure", nil)
	app.Find("text:Could not open the local workspace")
	app.Find("id:server-address")
	app.Press("role:button Retry")
	app.WaitFor("id:workspace-shell", 15*time.Second)

	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.Key("escape")
	app.WaitForGone("id:workspace-switcher-dialog", 10*time.Second)
	app.Find("id:workspace-shell")
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.Press("id:workspace-item-local-forget")
	app.WaitUntil(15*time.Second, func() bool {
		_, saved := app.Storage().GetItem(savedOriginKey)
		return !saved
	})
	reopened, err := inapp.Start(t.Context(), config)
	if err != nil {
		t.Fatalf("reopen %s after forgetting: %v", config.DataDir, err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUserKeepsTheMobileWorkspaceAboveTheKeyboard(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test sets keyboard insets on a headless iPhone.")
	}
	const height, keyboard = 550, 240
	env := core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, SafeArea: core.Edges{Top: 44, Bottom: 34}}
	app := nsgotest.Start(t, root, nsgotest.Size(390, height), nsgotest.Environment(env))
	connectionScroll := func() *nsgotest.View {
		t.Helper()
		for view := app.Find("id:server-address").Parent; view != nil; view = view.Parent {
			if view.Kind == nsgotest.KindScroll {
				return view
			}
		}
		t.Fatal("the connection form is not in a scroll view")
		return nil
	}
	withoutKeyboard := connectionScroll().Content.Height
	env.KeyboardHeight = keyboard
	app.SetEnvironment(env)
	scroll := connectionScroll()
	if b := scroll.Bounds(); b.Origin.Y+b.Size.Height != height || scroll.Content.Height-withoutKeyboard != keyboard {
		t.Errorf("connection must apply the keyboard inset only to scroll content: viewport=%+v, content increase=%v", b, scroll.Content.Height-withoutKeyboard)
	}

	app.Press("role:button Open Local Workspace")
	web := app.WaitFor("id:workspace-shell", 15*time.Second).Bounds()
	if bottom := web.Origin.Y + web.Size.Height; bottom != height-keyboard {
		t.Errorf("workspace bottom with the keyboard = %v, want %v", bottom, height-keyboard)
	}
	env.KeyboardHeight = 0
	app.SetEnvironment(env)
	web = app.Find("id:workspace-shell").Bounds()
	if bottom := web.Origin.Y + web.Size.Height; bottom != height {
		t.Errorf("workspace bottom with tabs = %v, want %v", bottom, height)
	}
	readyNavigation(t, app)
	app.SelectTab("id:tab-bar", 1)
	embeddedRoute(app, "/board")
	app.Emit(workspaceView, "hostMessage", `{"op":"ready","embedded":true}`)
	embeddedRoute(app, "/board")
	embeddedRoute(app, "/board/T-1")
	// The iPhone tab bar owns the bottom inset until a Web overlay hides it.
	web = app.Find("id:workspace-shell").Bounds()
	if bottom := web.Origin.Y + web.Size.Height; bottom != height {
		t.Errorf("task with tabs ends at %v, want %v", bottom, height)
	}
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
	web = app.Find("id:workspace-shell").Bounds()
	if bottom := web.Origin.Y + web.Size.Height; bottom != height-env.SafeArea.Bottom {
		t.Errorf("workspace bottom without the keyboard = %v, want %v", bottom, height-env.SafeArea.Bottom)
	}
}

func TestUserLocalWorkspaceDataDir(t *testing.T) {
	appDir := t.TempDir()
	override := t.TempDir()
	appDexDir := filepath.Join(appDir, "dex")
	for _, tc := range []struct {
		name     string
		appDir   string
		mac      bool
		override string
		want     string
	}{
		{"macOS default", appDir, true, "", appDexDir},
		{"macOS override", "", true, override, override},
		{"mobile default", appDir, false, "", appDexDir},
		{"mobile ignores override", appDir, false, override, appDexDir},
		{"macOS missing app directory", "", true, "", ""},
		{"mobile missing app directory", "", false, override, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEX_DATA_DIR", tc.override)
			got, err := localDataDir(tc.appDir, tc.mac)
			if tc.want == "" {
				if err == nil || err.Error() != "app data directory is not available" {
					t.Fatalf("expected a missing app data directory error, got %q, %v", got, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("local data directory = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestUserEntersServerOrigin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input string
		mac   bool
		want  string
	}{
		{" HTTPS://DEX.Example.COM:443/ ", false, "https://dex.example.com"},
		{"https://Dex.Example.com:8443", false, "https://dex.example.com:8443"},
		{"https://[2001:db8:0::1]/", false, "https://[2001:db8::1]"},
		{"http://127.0.0.1:8787/", true, "http://127.0.0.1:8787"},
		{"http://127.0.0.1:8787", false, ""},
		{"http://localhost:8787", true, ""},
		{"http://127.0.0.2:8787", true, ""},
		{"http://127.0.0.1.example.com:8787", true, ""},
		{"https://user:secret@dex.example.com", false, ""},
		{"https://dex.example.com/login", false, ""},
		{"https://dex.example.com/%2f", false, ""},
		{"https://dex.example.com?", false, ""},
		{"https://dex.example.com#", false, ""},
		{"https://dex.example.com:", false, ""},
		{"https://dex.example.com:0", false, ""},
		{"https://dex.example.com:65536", false, ""},
		{"https://0x7f.1", false, ""},
		{"https://[dex.example.com]", false, ""},
		{"https://[fe80::1%25en0]", false, ""},
		{"https://dex.example.com\\.invalid", false, ""},
		{"dex.example.com", false, ""},
	} {
		got, ok := webview.CanonicalOrigin(tc.input, tc.mac)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("canonicalOrigin(%q, %v) = %q, %v; want %q", tc.input, tc.mac, got, ok, tc.want)
		}
	}
}

func TestUserConnectionProbeNeverFollowsRedirect(t *testing.T) {
	t.Parallel()
	var arrivals atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		arrivals.Add(1)
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	if probe := probeDex(t.Context(), server.URL, true, nil); probe.err == nil {
		t.Fatal("connection succeeded through a redirect")
	}
	if n := arrivals.Load(); n != 0 {
		t.Fatalf("redirect destination received %d requests", n)
	}
}

func TestUserConnectionProbeRejectsUntrustedTLS(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("HTTP request reached the server without a trusted certificate")
	}))
	defer server.Close()

	if probe := probeDex(t.Context(), server.URL, false, nil); probe.err == nil {
		t.Fatal("connection accepted an untrusted TLS certificate")
	}
}

func TestUserConnectionProbeRequiresRemoteAuth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		mac      bool
		status   int
		wantAuth bool
		wantErr  error
	}{
		{"protected remote", false, http.StatusUnauthorized, true, nil},
		{"unauthenticated remote", false, http.StatusOK, false, errDexAuthRequired},
		{"protected Mac loopback", true, http.StatusUnauthorized, true, nil},
		{"unauthenticated Mac loopback", true, http.StatusOK, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/health" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Error("expected an unauthenticated GET /api/health")
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			if probe := probeDex(t.Context(), server.URL, tc.mac, server.Client().Transport); !errors.Is(probe.err, tc.wantErr) || probe.authRequired != tc.wantAuth {
				t.Fatalf("connection check: %+v; want auth %v, error %v", probe, tc.wantAuth, tc.wantErr)
			}
		})
	}
}

func TestUserRecoversSavedRemoteOnLaunch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, detail string
		serve        http.HandlerFunc
	}{
		{"unavailable", "HTTP 503", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}},
		{"transport failure", "EOF", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(tc.serve)
			t.Cleanup(server.Close)
			app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: server.URL}))
			app.WaitFor("text:"+tc.detail, 10*time.Second)
			assertRemoteRecovery(t, app, server.URL)
		})
	}
}

func TestUserWithoutSavedMacWorkspaceGetsSetup(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses a headless Mac.")
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:8787")
	if err != nil {
		t.Skipf("Mac default probe port is not available: %v", err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	app := startMacDesktop(t, root)
	app.WaitFor("text:dex service start", 10*time.Second)
	if app.Exists("id:workspace-recovery") || app.Find("id:server-address").Text != macDefaultOrigin {
		t.Fatal("Mac default without a saved selection must show the setup form")
	}
	if _, saved := app.Storage().GetItem(savedOriginKey); saved {
		t.Fatal("the Mac default must not be saved automatically")
	}
}

func TestUserRetriesFailedRemoteViewOrSwitchesDuringRetry(t *testing.T) {
	t.Parallel()
	for _, switchDuringRetry := range []bool{false, true} {
		name := "retry same workspace"
		if switchDuringRetry {
			name = "open setup during retry"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var probes atomic.Int32
			release := make(chan struct{})
			retryStarted := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/health" {
					http.NotFound(w, r)
					return
				}
				if probes.Add(1) == 2 {
					close(retryStarted)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)
			app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: server.URL}))
			app.WaitFor("id:workspace-shell", 10*time.Second)
			app.FindMounted(workspaceView)
			app.Emit("id:dex-workspace", "failure", nil)
			assertRemoteRecovery(t, app, server.URL)
			app.Find("text:Could not load the workspace view")

			app.Press("role:button Retry")
			select {
			case <-retryStarted:
			case <-time.After(5 * time.Second):
				t.Fatal("Retry did not probe the saved server")
			}
			assertRemoteRecovery(t, app, server.URL)
			app.Find("text:Connecting…")
			if !app.Find("role:button Retry").Props.Disabled {
				t.Fatal("Retry must be disabled while the probe is in progress")
			}
			if switchDuringRetry {
				app.ChooseMenu("Dex", "Switch Workspace…")
			}
			close(release)

			if switchDuringRetry {
				if form := app.WaitFor("id:server-address", 10*time.Second); form.Text != server.URL {
					t.Fatalf("setup address = %q, want %q", form.Text, server.URL)
				}
				app.Find("role:button Forget server")
				if app.Exists("id:workspace-recovery") || app.Exists("id:dex-workspace") || app.Exists("id:connection-status") || app.Exists("role:button Back to workspace") {
					t.Fatal("Retry must not leave a view or status in explicit setup")
				}
			} else {
				app.WaitFor("id:workspace-shell", 10*time.Second)
			}
			if got, _ := app.Storage().GetItem(savedOriginKey); got != server.URL || probes.Load() != 2 {
				t.Fatalf("Retry selection = %q, probes = %d; want %q and two probes", got, probes.Load(), server.URL)
			}
		})
	}
}

func TestUserSwitchesFromRecoveryWithoutLosingSavedServer(t *testing.T) {
	t.Parallel()
	saved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(saved.Close)
	candidate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(candidate.Close)
	app := startMacDesktop(t, root, nsgotest.Storage(map[string]string{savedOriginKey: saved.URL}))
	app.WaitFor("text:HTTP 503", 10*time.Second)
	assertRemoteRecovery(t, app, saved.URL)

	app.Press("role:button Switch Workspace")
	if got := app.Find("id:server-address").Text; got != saved.URL {
		t.Fatalf("setup address = %q, want %q", got, saved.URL)
	}
	app.Find("role:button Forget server")
	app.Clear("id:server-address")
	app.Type("id:server-address", candidate.URL)
	app.Press("role:button Connect")
	app.WaitFor("text:HTTP 503", 10*time.Second)
	if field := app.Find("id:server-address"); field.Text != candidate.URL || field.Props.Disabled {
		t.Fatalf("new address after failure: value %q, disabled %t", field.Text, field.Props.Disabled)
	}
	if got, _ := app.Storage().GetItem(savedOriginKey); got != saved.URL || app.Exists("id:workspace-recovery") {
		t.Fatalf("failed switch must keep selection %q and show the form; got %q", saved.URL, got)
	}
	if runtime.GOOS == "linux" {
		// The real Linux boundary refuses site-data clearing when forgetting a server.
		app.Press("role:button Forget server")
		app.WaitFor("text:Could not clear the WebView sign-in", 10*time.Second)
		if got, _ := app.Storage().GetItem(savedOriginKey); got != saved.URL || app.Exists("id:dex-workspace") {
			t.Fatalf("failed sign-in cleanup must keep selection %q; got %q", saved.URL, got)
		}
	}
}

func assertRemoteRecovery(t *testing.T, app *nsgotest.App, origin string) {
	t.Helper()
	app.Find("id:workspace-recovery")
	app.Find("text:" + origin)
	app.Find("role:button Retry")
	app.Find("role:button Switch Workspace")
	if app.Exists("id:server-address") || app.Exists("role:button Forget server") || len(app.QueryMounted("id:dex-workspace")) != 0 {
		t.Fatal("recovery must replace the workspace view without showing the setup form")
	}
}

func TestUserRetriesEditedMacAddressAndReturnsToWorkspace(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test uses a headless macOS environment.")
	}
	t.Setenv("DEX_DATA_DIR", t.TempDir())
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failing.Close()
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer healthy.Close()

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
			t.Fatal(err)
		}
		return root(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.WaitFor("id:workspace-shell", 15*time.Second)

	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.Press("id:add-server-button")
	app.Type("id:server-address", failing.URL)
	app.Press("role:button Connect")
	app.WaitFor("role:button Retry", 15*time.Second)

	statusText := app.Find("id:connection-status").Text
	if !strings.Contains(statusText, "HTTP 503") {
		t.Fatalf("connection status = %q; want HTTP 503 detail", statusText)
	}
	if strings.Contains(statusText, "dex service start") {
		t.Fatalf("connection status = %q; must not suggest dex service start for a custom port", statusText)
	}

	app.Key("escape")
	app.WaitForGone("id:workspace-switcher-dialog", 10*time.Second)
	app.Find("id:workspace-shell")
	if got, _ := app.Storage().GetItem(savedOriginKey); got != localWorkspaceTarget {
		t.Fatalf("saved workspace after Escape = %q, want %q", got, localWorkspaceTarget)
	}

	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.Press("id:add-server-button")
	app.Type("id:server-address", failing.URL)
	app.Press("role:button Connect")
	app.WaitFor("role:button Retry", 15*time.Second)

	app.Clear("id:server-address")
	app.Type("id:server-address", healthy.URL)
	app.Press("role:button Retry")
	app.WaitForGone("id:workspace-switcher-dialog", 15*time.Second)
	app.WaitFor("id:workspace-shell", 15*time.Second)
	if got, _ := app.Storage().GetItem(savedOriginKey); got != healthy.URL {
		t.Fatalf("saved workspace after edited Retry = %q, want %q", got, healthy.URL)
	}
}
