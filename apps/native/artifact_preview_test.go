package main

import (
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
		t.Skip("uses the headless macOS shell")
	}

	// Given an authenticated workspace with one interactive HTML version and one non-HTML version.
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
		case artifact.VersionURL(id, 3):
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Disposition", `attachment; filename="not-html.html"`)
			_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 1, 1)))
		case artifact.VersionURL(id, 4):
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", strconv.Itoa(5<<20+1))
			w.WriteHeader(http.StatusOK)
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
	app.Emit(renderer, "failure", nil)
	app.WaitFor(dialog+" >> text:This artifact could not be previewed. Use Download instead.", 10*time.Second)
	app.WaitForGone(renderer, 10*time.Second)
	preview(3)
	app.WaitFor(dialog+" >> text:This artifact is not HTML. Use Download instead.", 10*time.Second)
	app.WaitForGone(renderer, 10*time.Second)
	preview(4)
	app.WaitFor(dialog+" >> text:This artifact exceeds the 5 MiB preview limit. Use Download instead.", 10*time.Second)
	app.WaitForGone(renderer, 10*time.Second)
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

func TestUserBackDismissesNativeArtifactPreviewBeforeWebOverlayOrChat(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless Android Back driver and a local workspace")
	}
	var id string
	seed := func(cx *core.Scope) core.Node {
		dir := filepath.Join(cx.DataDir(), "dex")
		id, _ = writeSessionVersionNote(t, dir, "default", 42, "preview.html")
		writeNoteVersionWithSession(t, dir, id, 1, "default", 42, "preview.html", "<!doctype html><h1>Offline report</h1>")
		return root(cx)
	}
	app := nsgotest.Start(t, seed, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}),
		nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	embeddedRoute(app, "/b/default/s/42")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedTitle","route":"/b/default/s/42","title":"Workshop","main":false}`)
	app.WaitFor("id:route-header >> text:Workshop", 10*time.Second)

	// The native viewer is layered over a Web overlay in the child Chat.
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":true}`)
	app.Emit(workspaceView, "hostMessage", `{"op":"previewArtifact","version":1,"artifactId":`+strconv.Quote(id)+`}`)
	app.WaitFor("id:dex-artifact-preview", 10*time.Second)
	app.Back()
	app.WaitForGone("id:artifact-preview-dialog", 10*time.Second)
	app.WaitForGone("id:dex-artifact-preview", 10*time.Second)
	app.Find("id:route-header >> text:Workshop")
	if webCommand(app, "dex-native-back", "true") {
		t.Fatal("Back reached the Web overlay while the native viewer was open")
	}

	// The next Back reaches the Web overlay; only after it dismisses does Back return to Main.
	app.Back()
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-back", "true") })
	app.Find("id:route-header >> text:Workshop")
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedOverlay","open":false}`)
	app.Back()
	app.WaitFor("id:route-header >> text:Dex", 10*time.Second)
	app.WaitForGone("id:route-header >> text:Workshop", 10*time.Second)
}

func TestUserCannotPreviewHTMLOnIOSBefore184(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless iOS shell with an older OS version")
	}
	// Given an older iOS workspace offering an HTML version.
	var id string
	seed := func(cx *core.Scope) core.Node {
		dir := filepath.Join(cx.DataDir(), "dex")
		id, _ = writeSessionVersionNote(t, dir, "default", 42, "preview.html")
		writeNoteVersionWithSession(t, dir, id, 1, "default", 42, "preview.html", "<!doctype html><h1>Offline report</h1>")
		return root(cx)
	}
	app := nsgotest.Start(t, seed, nsgotest.Size(393, 852), nsgotest.Environment(core.Environment{
		OS: core.OSIOS, OSVersion: core.OSVersion{Major: 18, Minor: 3}, Idiom: core.IdiomPhone, ReduceMotion: true,
	}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor(workspaceView, 15*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	embeddedRoute(app, "/artifacts?artifact="+id)
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)

	// An otherwise valid preview request must not open a viewer on this OS version.
	app.Emit(workspaceView, "hostMessage", `{"op":"previewArtifact","version":1,"artifactId":`+strconv.Quote(id)+`}`)
	if app.Exists("id:artifact-preview-dialog") || app.Exists("id:dex-artifact-preview") {
		t.Fatal("the unsupported iOS viewer opened")
	}
}
