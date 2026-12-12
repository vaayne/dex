package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/internal/artifact"
)

func TestUserPreviewsHTMLAndCancelsOnBackReplacementAndWorkspaceSwitch(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless macOS shell with loopback HTTP")
	}

	// Given an authenticated workspace with one interactive HTML version and one slow version.
	const token = "artifact-preview-qa-token"
	dex := startNativeDexInDir(t, token, t.TempDir())
	id := uuid.NewV7().String()
	startSlow := make(chan bool, 4)
	stopSlow := make(chan struct{}, 4)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case artifact.VersionURL(id, 1):
			startSlow <- r.Header.Get("Authorization") == "Bearer "+token
			<-r.Context().Done()
			stopSlow <- struct{}{}
		case artifact.VersionURL(id, 2):
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="report.html"`)
			_, _ = io.WriteString(w, "<!doctype html><title>Preview proof</title>")
		default:
			dex.Handler().ServeHTTP(w, r)
		}
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	app := nsgotest.Start(t, root, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, ReduceMotion: true}),
		nsgotest.Storage(map[string]string{savedOriginKey: remote.URL}), nsgotest.Secrets(map[string]string{tokenAccount(remote.URL): token}))
	canvas := app.WaitFor(workspaceView, 15*time.Second).ID
	preview := func(version int) {
		app.Emit(workspaceView, "hostMessage", `{"op":"previewArtifact","artifactId":`+strconv.Quote(id)+`,"version":`+strconv.Itoa(version)+`}`)
	}
	const dialog = "id:artifact-preview-dialog"
	const renderer = "id:dex-artifact-preview"
	preview(1)
	if app.Exists(dialog) {
		t.Fatal("an unready workspace opened an Artifact preview")
	}
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	preview(0)
	if app.Exists(dialog) {
		t.Fatal("the host accepted a nonpositive Artifact version")
	}

	// Back dismisses the loading overlay before any underlying Chat/Web navigation and aborts the request.
	start := func() {
		t.Helper()
		preview(1)
		app.WaitFor(dialog+" >> text:Loading…", 10*time.Second)
		if !waitQuickAsk(t, startSlow) {
			t.Fatal("preview request did not use workspace authentication")
		}
	}
	start()
	app.Back()
	app.WaitForGone(dialog, 10*time.Second)
	waitQuickAsk(t, stopSlow)
	if webCommand(app, "dex-native-back", "true") || app.Find(workspaceView).ID != canvas {
		t.Fatal("closing preview sent Back into the canvas or replaced the canvas")
	}

	// The global Artifacts page forwards its standalone action to the separate
	// native viewer, but the old Chat must not open it during the route handoff.
	app.Press("id:desktop-sidebar >> id:sidebar-artifacts")
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", `"/artifacts"`) })
	preview(1)
	if app.Exists(dialog) {
		t.Fatal("the previous Chat opened a viewer during navigation to Artifacts")
	}
	embeddedRoute(app, "/artifacts")

	// A new request replaces a pending one. Only verified HTML mounts the isolated renderer.
	start()
	preview(2)
	waitQuickAsk(t, stopSlow)
	app.WaitFor(dialog+" >> text:report.html", 10*time.Second)
	app.WaitFor(renderer, 10*time.Second)
	app.AccessibilityAction("id:close-artifact-preview", core.ActionActivate)
	app.WaitForGone(dialog, 10*time.Second)

	// Opening the workspace switcher closes the viewer and aborts the old workspace's transfer.
	start()
	app.OpenLinks(webview.SettingsURL)
	app.WaitFor("id:workspace-switcher-dialog", 10*time.Second)
	app.WaitForGone(dialog, 10*time.Second)
	waitQuickAsk(t, stopSlow)
	app.AccessibilityAction("id:workspace-item-local", core.ActionActivate)
	app.WaitForGone("id:workspace-switcher-dialog", 15*time.Second)
	app.WaitUntil(15*time.Second, func() bool { return app.Exists(workspaceView) && app.Find(workspaceView).ID != canvas })
	if app.Exists(dialog) {
		t.Fatal("the new workspace inherited the old preview")
	}
}
