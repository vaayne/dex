//go:build darwin && !ios

package webview

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vaayne/dex/apps/native/internal/inapp"

	"github.com/ebitengine/purego/objc"
)

func TestUserReopensTailRemote(t *testing.T) {
	startApplePreviewTest(t)
	events := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<!doctype html><body>Viewer fixture<script>
 const seen=localStorage.getItem('seen');
 localStorage.setItem('seen','yes');
 fetch('/'+(window.webkit?.messageHandlers?.dexHost?'unsafe':seen||'first'))
 </script>`)
		} else if r.URL.Path != "/favicon.ico" {
			events <- r.URL.Path
		}
	}))
	defer server.Close()
	ws := startArtifactWorkspace(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<body>Chat</body>") }))
	runApplePreviewMain(t, func() { ws.page.view.Send(dexSel("setFrame:"), dexRect{Width: 1000, Height: 650}) })
	for i, want := range []string{"/first", "/yes", "/first"} {
		if i == 2 {
			ws = startArtifactWorkspace(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<body>Other workspace</body>") }))
			runApplePreviewMain(t, func() { ws.page.view.Send(dexSel("setFrame:"), dexRect{Width: 1000, Height: 650}) })
		}
		ws.eval(fmt.Sprintf(`webkit.messageHandlers.dexHost.postMessage(JSON.stringify({op:"tailRemote",url:%q,x:.34,y:0,width:.66,height:1}))`, server.URL))
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("fixture %s", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no viewer response")
		}
		var view objc.ID
		runApplePreviewMain(t, func() {
			view = ws.page.viewer
			if view == 0 || view.Send(dexSel("superview")) != ws.page.view || objc.Send[dexRect](view, dexSel("frame")).Width != 660 {
				t.Error("wrong embedded frame")
			}
		})
		ws.eval(`webkit.messageHandlers.dexHost.postMessage('{"op":"tailRemote","width":1,"height":1}');webkit.messageHandlers.dexHost.postMessage("expanded")`)
		ws.expect("expanded")
		runApplePreviewMain(t, func() {
			if view != ws.page.viewer || objc.Send[dexRect](view, dexSel("frame")).Width != 1000 {
				t.Error("viewer did not expand in place")
			}
		})
		ws.eval(`webkit.messageHandlers.dexHost.postMessage('{"op":"tailRemote"}');webkit.messageHandlers.dexHost.postMessage("closed")`)
		ws.expect("closed")
		runApplePreviewMain(t, func() {
			if ws.page.viewer != 0 {
				t.Error("viewer still attached")
			}
		})
	}
}

func TestHostClosesTailRemoteWithNilValue(t *testing.T) {
	startApplePreviewTest(t)
	loaded := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<!doctype html><body>Viewer</body>`)
			select {
			case loaded <- struct{}{}:
			default:
			}
		}
	}))
	defer server.Close()
	ws := startArtifactWorkspace(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<body>Chat</body>") }))
	runApplePreviewMain(t, func() { ws.page.view.Send(dexSel("setFrame:"), dexRect{Width: 1000, Height: 650}) })
	ws.eval(fmt.Sprintf(`webkit.messageHandlers.dexHost.postMessage(JSON.stringify({op:"tailRemote",url:%q,x:0,y:0,width:1,height:1}))`, server.URL))
	select {
	case <-loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("tail remote viewer did not load")
	}
	runApplePreviewMain(t, func() {
		if ws.page.viewer == 0 {
			t.Fatal("tail remote viewer not attached")
		}
		(&dexWorkspaceHost{page: ws.page}).Command("closeTailRemote", nil)
		if ws.page.viewer != 0 {
			t.Fatal("closeTailRemote command with nil value left viewer attached")
		}
	})
}

func TestUserOpensTailRemoteFromChat(t *testing.T) {
	startApplePreviewTest(t)
	instance, err := inapp.Start(t.Context(), inapp.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { instance.Close() })
	ws := startArtifactWorkspace(t, instance.Handler())
	runApplePreviewMain(t, func() { ws.page.view.Send(dexSel("setFrame:"), dexRect{Width: 1000, Height: 650}) })
	ready := false
	for {
		select {
		case raw := <-ws.events:
			if raw == "same" {
				return
			}
			if ready {
				continue
			}
			var msg struct {
				Op       string `json:"op"`
				Embedded bool   `json:"embedded"`
			}
			if json.Unmarshal([]byte(raw), &msg) == nil && msg.Op == "ready" && !msg.Embedded {
				ready = true
				ws.eval(`{
					const deadline = performance.now() + 10000;
					function waitFor(read, act) {
						const value = read();
						if (value) act(value);
						else if (performance.now() < deadline) setTimeout(() => waitFor(read, act), 20);
					}
					waitFor(() => document.querySelector('button[aria-label="More"]'), (more) => {
						more.click();
						waitFor(() => [...document.querySelectorAll('[role="menuitem"]')].find(
							(item) => /^Desktop\s*Local$/.test(item.textContent.trim())
						), (desktop) => {
							desktop.click();
							waitFor(() => document.body.textContent.includes('own desktop'),
								() => webkit.messageHandlers.dexHost.postMessage('same'));
						});
					});
				}`)
			}
		case <-ws.ctx.Done():
			if !ready {
				t.Fatal("missing thin shell readiness")
			}
			t.Fatal("missing same device warning")
		}
	}
}
