//go:build darwin && !tvos && !watchos

package webview

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func previewTestMain(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	if err := dexOnAppleMain(func() { defer close(done); run() }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Apple main queue did not finish")
	}
}

func requireApplePreview(t *testing.T) {
	t.Helper()
	if nsgotest.Target() == "" {
		t.Skip("a native Apple run is required")
	}
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "HTML preview fixture"} })
	var supported bool
	previewTestMain(t, func() { supported = SupportsHTMLPreview() })
	if !supported {
		t.Skip("this iOS WebKit has no public file picker veto")
	}
}

func previewTestContainer() objc.ID {
	class := "UIView"
	if runtime.GOOS == "darwin" {
		class = "NSView"
	}
	return dexClass(class).Send(dexSel("alloc")).Send(dexSel("initWithFrame:"), dexRect{Width: 300, Height: 240})
}

func TestUserAppleHTMLPreviewClipsWithoutCoveringItsNeighbor(t *testing.T) {
	requireApplePreview(t)
	previewTestMain(t, func() {
		if err := dexLoadWebKit(); err != nil {
			t.Error(err)
			return
		}
		container := previewTestContainer()
		defer container.Send(dexSel("release"))
		neighbor := previewTestContainer()
		defer neighbor.Send(dexSel("release"))
		container.Send(dexSel("addSubview:"), neighbor)
		p := newDexPreview(container)
		if p == nil {
			t.Error("WebKit could not create the preview")
			return
		}
		// The lower sibling represents the workspace. No macOS input permission is needed
		// to check which real AppKit/UIKit subtree wins native hit testing.
		hitPreview := func(x, y float64) (preview, workspace bool) {
			point := struct{ X, Y float64 }{x, y}
			var hit objc.ID
			if runtime.GOOS == "darwin" {
				point.Y = 240 - y
				hit = container.Send(dexSel("hitTest:"), point)
			} else {
				hit = container.Send(dexSel("hitTest:withEvent:"), point, objc.ID(0))
			}
			for view := hit; view != 0 && view != container; view = view.Send(dexSel("superview")) {
				preview = preview || view == p.clip
				workspace = workspace || view == neighbor
			}
			return preview, workspace
		}
		checkHit := func(x, y float64, wantPreview bool) {
			if preview, workspace := hitPreview(x, y); preview != wantPreview || workspace == wantPreview {
				t.Errorf("hit at (%.0f, %.0f): preview=%t, workspace=%t; want preview=%t", x, y, preview, workspace, wantPreview)
			}
		}
		full := PreviewRect{X: 60, Y: 40, Width: 180, Height: 120}
		p.place(container, PreviewUpdate{Frame: full, Clip: &full})
		checkHit(100, 60, true)
		checkHit(20, 60, false)

		// Scroll the slot 70 points up while the viewport clip starts at y=25.
		scrolled := PreviewRect{X: 60, Y: -30, Width: 180, Height: 120}
		clip := PreviewRect{X: 60, Y: 25, Width: 180, Height: 65}
		p.place(container, PreviewUpdate{Frame: scrolled, Clip: &clip})
		frame := objc.Send[dexRect](p.clip, dexSel("frame"))
		page := objc.Send[dexRect](p.view, dexSel("frame"))
		wantY := float64(25)
		if runtime.GOOS == "darwin" {
			wantY = 150
		}
		if frame != (dexRect{X: 60, Y: wantY, Width: 180, Height: 65}) || page.Width != 180 || page.Height != 120 {
			t.Errorf("scrolled clip=%+v and full preview=%+v", frame, page)
		}
		checkHit(100, 60, true)
		checkHit(100, 10, false)
		p.place(container, PreviewUpdate{Frame: scrolled})
		if !objc.Send[bool](p.clip, dexSel("isHidden")) {
			t.Error("offscreen preview was not hidden")
		}
		checkHit(100, 60, false)
		p.clip.Send(dexSel("retain"))
		p.close()
		if p.clip.Send(dexSel("superview")) != 0 {
			t.Error("closed preview is still attached")
		}
		p.clip.Send(dexSel("release"))
	})
}

func TestUserAppleHTMLPreviewRunsABoundedFixtureWithoutWorkspaceCredentials(t *testing.T) {
	requireApplePreview(t)
	const fixtureToken = "isolated-preview-fixture-session"
	type observation struct {
		status  int
		session bool
	}
	reads := make(chan observation, 4)
	chart := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workspace":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<script>fetch('/check-workspace')</script>`)
		case "/check-workspace":
			cookie, _ := r.Cookie("dex_session")
			present := cookie != nil && cookie.Value == fixtureToken
			status := http.StatusUnauthorized
			if present {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			reads <- observation{status, present}
		case "/chart.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `window.plot = (value) => { document.querySelector('meter').value = value; }`)
		case "/chart-value":
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"value":7}`)
		case "/result":
			chart <- r.URL.Query().Get("state")
			w.Header().Set("Access-Control-Allow-Origin", "*")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	var container objc.ID
	var page *dexAppleWebView
	var p *dexPreview
	var setupErr error
	previewTestMain(t, func() {
		container = previewTestContainer()
		origin, _ := dexParseOrigin(server.URL)
		page, setupErr = newDexAppleWebView(origin, dexStoreID(server.URL), func(string, any) {}, true)
		if setupErr == nil {
			page.view.Send(dexSel("setFrame:"), dexRect{Width: 300, Height: 240})
			container.Send(dexSel("addSubview:"), page.view)
			page.loadWorkspace(server.URL, Config{Origin: server.URL, InitialPath: "/workspace", AuthToken: fixtureToken, Embedded: true})
		}
	})
	t.Cleanup(func() {
		previewTestMain(t, func() {
			p.close()
			if page != nil {
				page.close()
			}
			container.Send(dexSel("release"))
		})
		done := make(chan error, 1)
		previewTestMain(t, func() { dexRemoveStore(dexStoreID(server.URL), func(err error) { done <- err }) })
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("WebKit did not clean up the fixture cookie store")
		}
	})
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	read := func() observation {
		t.Helper()
		select {
		case got := <-reads:
			return got
		case <-time.After(10 * time.Second):
			t.Fatal("the fixture did not receive a read-only request")
			return observation{}
		}
	}
	if got := read(); got.status != 200 || !got.session {
		t.Fatalf("workspace read = %+v; expected a signed-in workspace", got)
	}
	address, err := json.Marshal(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`<!doctype html><meta charset="utf-8"><script src="` + server.URL + `/chart.js"></script>
<meter value="2" max="10"></meter><button>Load chart data</button><script>
const base = ` + string(address) + `;
const meter = document.querySelector('meter');
const button = document.querySelector('button');
button.addEventListener('click', async () => {
  const before = meter.value;
  plot((await (await fetch(base + '/chart-value')).json()).value);
  const workspaceBridge = !!globalThis.webkit?.messageHandlers?.dexHost || !!globalThis.webkit?.messageHandlers?.dexLocal;
  await fetch(base + '/result?state=' + [before,meter.value,workspaceBridge,location.origin].join(','));
});
fetch(base + '/check-workspace', {mode:'no-cors', credentials:'include'}).then(() => button.click());
</script>`)
	previewTestMain(t, func() {
		p = newDexPreview(container)
		if p == nil {
			return
		}
		configuration := p.view.Send(dexSel("configuration"))
		if objc.Send[bool](configuration.Send(dexSel("websiteDataStore")), dexSel("isPersistent")) ||
			configuration.Send(dexSel("urlSchemeHandlerForURLScheme:"), dexNSString("dex-local")) != 0 {
			t.Error("preview has a persistent data store or a private local scheme handler")
		}
		frame := PreviewRect{Width: 300, Height: 240}
		p.place(container, PreviewUpdate{Frame: frame, Clip: &frame})
		p.load(body)
	})
	if p == nil {
		t.Fatal("WebKit could not create the preview")
	}
	if got := read(); got.status != 401 || got.session {
		t.Fatalf("preview read = %+v; expected 401 without a workspace session", got)
	}
	select {
	case result := <-chart:
		if result != "2,7,false,null" {
			t.Fatalf("preview chart, bridge and origin = %q, want 2,7,false,null", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture did not update the meter in WebKit")
	}
}
