//go:build darwin && !tvos && !watchos

package webview

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/apps/native/internal/bridge"
	web "github.com/recally-io/dex/apps/web"
)

func TestUserRunsInlineArtifactsInWebKitWithoutExternalOrWorkspaceHTTPRequests(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "macos" {
		t.Skip("requires real macOS WebKit")
	}
	// The probes exercise HTTP and host bridge paths. They are not a test of
	// transport-level isolation (e.g. WebRTC traffic is outside this boundary).
	for _, mode := range []string{"RemoteAuthenticated", "RemoteLoopback", "Local"} {
		t.Run(mode, func(t *testing.T) {
			var outsideRequests, workspaceRequests, transfers atomic.Int32
			outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { outsideRequests.Add(1) }))
			t.Cleanup(outside.Close)
			const id = "49b8a932-8c61-403e-bed5-ed911758f919"
			const path = "/api/artifacts/" + id + "/versions/"
			const inline = "dex-artifact://inline" + path
			const viewer = "dex-artifact://viewer" + path
			const token = "preview-test-token"
			const a = "5bdaaba4-f457-48ea-b8e3-a6704117c9e8"
			const b = "b82c14b8-852c-4d6b-89c5-16258e63834d"
			const c = "ed26e4b7-76c0-4a17-9596-f90fca17fc33"
			const fixture = `
   const post = (v) => webkit.messageHandlers.dexHost.postMessage(v);
   window.addEventListener('message', (event) => {
      if (event.origin !== 'null' || !String(event.data).startsWith('ran:')) return;
      const frame = [...document.querySelectorAll('iframe')].find(element => element.contentWindow === event.source);
      if (frame) post(frame.name + ':' + event.data);
   });
   window.addEventListener('dex-artifact-preview-armed', (event) => {
      const {url, instance} = event.detail;
      const frame = document.createElement('iframe');
      frame.sandbox = 'allow-scripts';
      frame.referrerPolicy = 'no-referrer';
      frame.name = instance;
      frame.src = url;
      document.body.append(frame);
   });
   window.addEventListener('dex-native-artifact-visibility', (event) => {
     if (event.detail !== false) return;
     const frame = document.querySelector('iframe[src^="dex-artifact:"]');
     frame?.addEventListener('load', () => { if (frame.src === 'about:blank') post('empty-frame-loaded'); }, {once:true});
   });
   window.addEventListener('dex-artifact-preview-error', (event) => {
     const {url, instance, code} = event.detail;
     post([url,instance,code].join('|'));
   });
   `
			work := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/assets/preview-fixture.js" {
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					fmt.Fprint(w, fixture)
					return
				}
				if r.URL.Path != "/" {
					workspaceRequests.Add(1)
					http.Error(w, "unexpected workspace request", http.StatusNotFound)
					return
				}
				if mode == "RemoteAuthenticated" {
					cookie, err := r.Cookie("dex_session")
					if err != nil || cookie.Value != token {
						t.Error("WebKit fixture did not see the workspace auth cookie")
					}
				}
				if mode != "Local" && (!strings.Contains(r.UserAgent(), artifactPreviewUA) || !strings.Contains(r.UserAgent(), artifactViewerUA) || !strings.Contains(r.UserAgent(), artifactPreviewRouteUA)) {
					t.Error("embedded workspace did not advertise both preview capabilities")
				}
				w.Header().Set(web.SPAIndexHeader, "1")
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Content-Security-Policy", "frame-src dex-artifact:; object-src 'none'; frame-ancestors 'none'")
				fmt.Fprint(w, `<!doctype html><body><script src="/assets/preview-fixture.js"></script>`)
			})
			server := httptest.NewServer(work)
			t.Cleanup(server.Close)
			workspaceURL := server.URL
			local := bridge.New(work)
			config := Config{Origin: workspaceURL, InitialPath: "/", Embedded: true, ArtifactPreviewRoute: func() string { return "/" }, artifactRoute: new(atomic.Pointer[artifactPreviewRoute])}
			if mode == "RemoteAuthenticated" {
				config.AuthToken = token
			}
			if mode == "Local" {
				config.Origin, workspaceURL = LocalTarget, bridge.AppleOrigin
			}
			heldStarted, heldDone := make(chan struct{}), make(chan struct{})
			held := make(chan struct{})
			defer close(held)
			var retries atomic.Int32
			oldRetryStarted, oldRetryCanceled := make(chan struct{}), make(chan struct{})
			pendingHideStarted, pendingHideCanceled := make(chan struct{}), make(chan struct{})
			oldRetryRelease := make(chan struct{})
			releaseOldRetry := sync.OnceFunc(func() { close(oldRetryRelease) })
			defer releaseOldRetry()
			config.DownloadArtifact = func(ctx context.Context, artifactID string, version int, limit int64) ([]byte, string, error) {
				transfers.Add(1)
				if artifactID != id {
					return nil, "", fmt.Errorf("unknown Artifact ID %q", artifactID)
				}
				switch version {
				case 2:
					return []byte("\x89PNG"), "image/png", nil
				case 3:
					if limit == artifactInlineLimit {
						return nil, "", ErrArtifactTooLarge
					}
				case 4:
					close(heldStarted)
					<-ctx.Done()
					close(heldDone)
					<-held // Deliberately reply late, after native close/cancellation.
					return nil, "", ctx.Err()
				case 5:
					switch retries.Add(1) {
					case 1:
						close(oldRetryStarted)
						<-ctx.Done()
						close(oldRetryCanceled)
						<-oldRetryRelease // Reply after the next attempt starts.
						return nil, "", fmt.Errorf("canceled transfer replied late: %w", ctx.Err())
					case 2:
						return nil, "", fmt.Errorf("artifact transfer temporarily unavailable")
					}
				case 6:
					close(pendingHideStarted)
					<-ctx.Done()
					close(pendingHideCanceled)
					return nil, "", ctx.Err()
				}
				// All subresource probes need to fail at the browser, not via CORS at the servers.
				// One frame attempts a refresh; the other attempts script-driven navigation.
				refresh := ""
				if version == 3 {
					refresh = fmt.Sprintf(`<meta http-equiv="refresh" content="0; url=%s/refresh">`, outside.URL)
				}
				body := fmt.Sprintf(`<!doctype html>%s<style>body {color:rgb(19,20,21)}</style><body><input type="file" id="file">
    <img src="%s/image"><script src="%s/script"></script><script>
      try { webkit.messageHandlers.dexHost.postMessage('untrusted dexHost'); } catch (_) {}
      try { webkit.messageHandlers.dexLocal.postMessage('untrusted dexLocal'); } catch (_) {}
      const external = %q, workspace = %q;
      const xhr = new XMLHttpRequest();
      const xhrBlocked = new Promise((done) => { xhr.onerror = () => done(true); xhr.onload = () => done(false); });
      xhr.open('GET',external+'/xhr'); xhr.send();
      window.open(external+'/popup');
      document.getElementById('file').click();
      Promise.all([
       xhrBlocked,
       fetch(external+'/fetch').then(()=>false,()=>true),
       fetch(workspace+'/api/bots').then(()=>false,()=>true),
      ]).then((checks) => {
       parent.postMessage('ran:' + %d + ':' + self.origin + ':' + getComputedStyle(document.body).color + ':' + checks.every(Boolean), '*');
       if (%d === 1) location.href = workspace+'/untrusted-location';
      });
    </script>`, refresh, outside.URL, outside.URL, outside.URL, workspaceURL, version, version)
				return []byte(body), "text/html", nil
			}
			nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Inline preview fixture"} })
			events := make(chan string, 32)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var page *dexAppleWebView
			main := func(fn func()) {
				t.Helper()
				done := make(chan struct{})
				if err := dexOnAppleMain(func() { defer close(done); fn() }); err != nil {
					t.Fatal(err)
				}
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			var err error
			main(func() {
				origin, _ := dexParseOrigin(workspaceURL)
				page, err = makeDexAppleWebView(origin, dexStoreID(workspaceURL), func(event string, data any) {
					switch event {
					case "localStatic", "localMessage":
						local.HandleMessage(ctx, data.(string), event == "localStatic", func(command string, value any) {
							_ = dexOnAppleMain(func() {
								if dexWebViews[page.delegate] == page {
									page.command(command, value.(string))
								}
							})
						})
					case "hostMessage":
						events <- data.(string)
					case "finished", "failure", "blocked", "openPanel":
						events <- event
					}
				}, config)
				if err == nil {
					page.loadWorkspace(workspaceURL, config)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			t.Cleanup(func() {
				if !closed {
					done := make(chan struct{})
					if err := dexOnAppleMain(func() { page.close(); close(done) }); err != nil {
						t.Error(err)
						return
					}
					select {
					case <-done:
					case <-time.After(10 * time.Second):
						t.Error("close did not reach Apple main queue")
					}
				}
			})
			wait := func(want string) {
				t.Helper()
				select {
				case got := <-events:
					if got != want {
						t.Fatalf("WebKit event = %q, want %q", got, want)
					}
				case <-ctx.Done():
					t.Fatalf("missing %q, transfers %d, HTTP requests %d/%d", want, transfers.Load(), outsideRequests.Load(), workspaceRequests.Load())
				}
			}
			evaluate := func(source string) {
				main(func() { page.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(source), 0) })
			}
			message := func(op, url, instance string) string {
				msg, _ := json.Marshal(map[string]string{"op": op, "url": url, "instance": instance})
				payload, _ := json.Marshal(string(msg))
				return "post(" + string(payload) + ");"
			}
			arm := func(url, instance string) string { return message("armArtifactPreview", url, instance) }
			waitSignal := func(signal <-chan struct{}, description string) {
				t.Helper()
				select {
				case <-signal:
				case <-ctx.Done():
					t.Fatal(description)
				}
			}
			ran := func(version int, instance string) string {
				return fmt.Sprintf("%s:ran:%d:null:rgb(19, 20, 21):true", instance, version)
			}
			wait("finished")
			setRoute := func(href string) {
				grant := &artifactPreviewRoute{href: href}
				config.artifactRoute.Store(grant)
				main(func() { page.setArtifactPreviewRoute(grant) })
			}
			setRoute("/")
			evaluate(`const unarmed = document.createElement('iframe'); unarmed.src = ` + fmt.Sprintf("%q", inline+"1") + `; document.body.append(unarmed);`)
			evaluate(arm(inline+"2", a))
			wait(inline + "2|" + a + "|not_html")
			evaluate(arm(inline+"3", a))
			wait(inline + "3|" + a + "|too_large")
			evaluate(arm(inline+"1", a) + arm(inline+"1", b))
			both := map[string]bool{ran(1, a): true, ran(1, b): true}
			for range 2 {
				select {
				case got := <-events:
					if !both[got] {
						t.Fatalf("expected each duplicate URL frame once, got %q", got)
					}
					delete(both, got)
				case <-ctx.Done():
					t.Fatal("both same-URL frames did not run")
				}
			}
			evaluate(arm(viewer+"3", a))
			wait(ran(3, a))

			// A discarded attempt cannot publish an error for its newer same-URL
			// replacement. A real failure still identifies its own instance, and
			// a subsequent retry of that exact URL loads normally.
			evaluate(arm(viewer+"5", a))
			waitSignal(oldRetryStarted, "first retry did not start")
			evaluate(message("disarmArtifactPreview", viewer+"5", a) + arm(viewer+"5", b))
			waitSignal(oldRetryCanceled, "disarm did not cancel the old transfer")
			wait(viewer + "5|" + b + "|unavailable")
			evaluate(arm(viewer+"5", c))
			releaseOldRetry()
			wait(ran(5, c))

			// The shell keeps this document alive while displaying its native
			// Sessions page. Hide cancels a transfer and revokes loaded browsing
			// contexts before the same workspace can arm a fresh match on return.
			evaluate(arm(viewer+"6", a))
			waitSignal(pendingHideStarted, "transfer to be canceled while hidden did not start")
			hide := &artifactPreviewRoute{}
			config.artifactRoute.Store(hide)
			// The shared gate denies messages even before the Apple command arrives.
			evaluate(arm(inline+"1", a) + `post('hidden-attempt');`)
			wait("hidden-attempt")
			main(func() { page.setArtifactPreviewRoute(hide) })
			waitSignal(pendingHideCanceled, "native canvas hide did not cancel transfer")
			wait("empty-frame-loaded")
			evaluate(`post('hidden-frames:' + document.querySelectorAll('iframe[src^="dex-artifact:"]').length);`)
			wait("hidden-frames:0")
			if got := transfers.Load(); got != 9 {
				t.Fatalf("hidden workspace started an Artifact transfer: got %d total transfers, want 9", got)
			}
			setRoute("/")
			evaluate(arm(inline+"1", a))
			wait(ran(1, a))

			// A still-visible canvas can switch routes. Seeing a new href in
			// the SPA is insufficient until the shell confirms that exact route.
			evaluate(`history.replaceState(null, '', '/next?fixture=1'); post('route-moved');`)
			wait("route-moved")
			evaluate(arm(inline+"1", b) + `post('unconfirmed-attempt');`)
			wait("unconfirmed-attempt")
			if got := transfers.Load(); got != 10 {
				t.Fatalf("unconfirmed route started an Artifact transfer: got %d total transfers, want 10", got)
			}
			setRoute("/next?fixture=1")
			wait("empty-frame-loaded")
			evaluate(arm(inline+"1", b))
			wait(ran(1, b))

			evaluate(arm(viewer+"4", b))
			select {
			case <-heldStarted:
			case <-ctx.Done():
				t.Fatal("late transfer did not start")
			}
			main(func() { page.close(); closed = true })
			select {
			case <-heldDone:
			case <-ctx.Done():
				t.Fatal("closing WebView did not cancel transfer")
			}
			if got := transfers.Load(); got != 12 {
				t.Errorf("got %d transfers, want one per visible trusted arm and none for the unarmed frame", got)
			}
			if outsideRequests.Load() != 0 || workspaceRequests.Load() != 0 {
				t.Fatalf("HTTP requests outside preview: %d outside, %d workspace", outsideRequests.Load(), workspaceRequests.Load())
			}
		})
	}
}
