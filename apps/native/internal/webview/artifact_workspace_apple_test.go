//go:build darwin && !tvos && !watchos

package webview

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/apps/native/internal/bridge"
)

const artifactProbeFixed = "/api/artifacts/49b8a932-8c61-403e-bed5-ed911758f919/versions/1"

func TestUserRunsIsolatedArtifactsInAppleWorkspace(t *testing.T) {
	t.Parallel()
	startApplePreviewTest(t)
	var outsideNavigations atomic.Int32
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/script" {
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `window.loadedExternal = true;`)
			return
		}
		outsideNavigations.Add(1)
	}))
	t.Cleanup(outside.Close)
	const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO3+HeQAAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"Remote", "Local"} {
		t.Run(mode, func(t *testing.T) {
			var privateHits, navigations atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/":
					w.Header().Set("Content-Type", "text/html")
					w.Header().Set("Content-Security-Policy", "frame-src data:")
					w.Header().Set("Set-Cookie", "fixture=workspace; Path=/")
					fmt.Fprintf(w, `<title>Workspace</title><script src="/assets/normal.js"></script><body><img id="workspace-png" src=%q></body>`, artifactProbeFixed)
				case r.URL.Path == "/assets/normal.js":
					w.Header().Set("Content-Type", "text/javascript")
					fmt.Fprint(w, `window.workspaceScript = true;`)
				case r.URL.Path == artifactProbeFixed:
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(png)
				case strings.HasPrefix(r.URL.Path, "/api/bots/"):
					w.Header().Set("Content-Type", "image/png") // Let the response veto decide.
					fmt.Fprint(w, "source bytes")
				case strings.HasPrefix(r.URL.Path, "/private-probe/"):
					privateHits.Add(1)
					w.Header().Set("Access-Control-Allow-Origin", "*")
					if r.URL.Path == "/private-probe/img" {
						w.Header().Set("Content-Type", "image/png")
						_, _ = w.Write(png)
					} else {
						w.Header().Set("Content-Type", "text/javascript")
						fmt.Fprint(w, `window.loadedPrivate = true;`)
					}
				default:
					navigations.Add(1)
					http.NotFound(w, r)
				}
			})
			config := Config{Origin: LocalTarget, InitialPath: "/", Embedded: true}
			if mode == "Remote" {
				server := httptest.NewServer(handler)
				t.Cleanup(server.Close)
				config.Origin = server.URL
			}
			workspace := startArtifactWorkspace(t, config, handler)
			workspace.eval(`webkit.messageHandlers.dexHost.postMessage(['workspace', window.workspaceScript, document.getElementById('workspace-png').naturalWidth].join('|'));`)
			workspace.expect("workspace|true|1")
			workspace.checkInline(outside.URL)
			if navigations.Load() != 0 || outsideNavigations.Load() != 0 {
				t.Fatal("inline Artifact navigated the workspace or opened an outside page")
			}
			if mode == "Local" {
				workspace.checkPrivateResources(outside.URL + "/script")
				if privateHits.Load() != 0 {
					t.Fatal("inline Artifact reached the private Local handler")
				}
			}
			workspace.checkRawNavigation()
		})
	}
}

func (workspace *artifactWorkspaceFixture) checkInline(outside string) {
	workspace.t.Helper()
	body := fmt.Sprintf(`<body><input type="file" id="file"><script>
const base = %[1]q, workspace = %[2]q;
try { webkit.messageHandlers.dexHost.postMessage('untrusted dexHost'); } catch (_) {}
try { webkit.messageHandlers.dexLocal.postMessage('untrusted dexLocal'); } catch (_) {}
let hasCookies = false; try { hasCookies = document.cookie.includes('fixture='); } catch (_) {}
window.open(base+'/popup'); document.getElementById('file').click();
parent.postMessage(['ran', self.origin, hasCookies].join('|'), '*');
location.href = workspace+'/navigate';</script>`, outside, workspace.address)
	workspace.eval(fmt.Sprintf(`const post = value => webkit.messageHandlers.dexHost.postMessage(value);
		const seen = new Set();
		window.addEventListener('message', event => {
			if (event.origin === 'null' && event.data === 'ran|null|false') {
				seen.add(event.source);
				if (seen.size === 2) post(document.title+'|two separate frames ran');
			}
		});
		for (let i = 0; i < 2; i++) {
			const frame = document.createElement('iframe');
			frame.sandbox = 'allow-scripts'; frame.src = %q;
			document.body.append(frame);
		}`, artifactPreviewPrefix+base64.StdEncoding.EncodeToString([]byte(body))))
	workspace.expect("Workspace|two separate frames ran")
}

type artifactWorkspaceFixture struct {
	t       *testing.T
	ctx     context.Context
	address string
	page    *dexAppleWebView
	events  chan string
}

func startArtifactWorkspace(t *testing.T, config Config, handler http.Handler) *artifactWorkspaceFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	fixture := &artifactWorkspaceFixture{t: t, ctx: ctx, address: config.Origin, events: make(chan string, 16)}
	if config.Origin == LocalTarget {
		fixture.address = bridge.AppleOrigin
	}
	local := bridge.New(handler)
	result := make(chan error, 1)
	runApplePreviewMain(t, func() {
		origin, _ := dexParseOrigin(fixture.address)
		openDexAppleWebView(origin, uuid.Nil(), func(name string, data any) {
			switch name {
			case "localMessage", "localStatic":
				local.HandleMessage(ctx, data.(string), name == "localStatic", func(command string, value any) {
					_ = dexOnAppleMain(func() {
						if p := fixture.page; dexWebViews[p.delegate] == p {
							p.command(command, value.(string))
						}
					})
				})
			case "hostMessage":
				fixture.events <- data.(string)
			case "finished", "openPanel", "failure", "blocked":
				fixture.events <- name
			}
		}, config, func(page *dexAppleWebView, err error) {
			fixture.page = page
			if err == nil {
				page.loadWorkspace(fixture.address, config)
			}
			result <- err
		})
	})
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("could not open WebKit fixture")
	}
	t.Cleanup(func() { runApplePreviewMain(t, fixture.page.close) })
	fixture.expect("finished")
	return fixture
}

func startApplePreviewTest(t *testing.T) {
	t.Helper()
	if nsgotest.Target() != "macos" {
		t.Skip("requires real macOS WebKit")
	}
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Artifact fixture"} })
}

func runApplePreviewMain(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	if err := dexOnAppleMain(func() { defer close(done); fn() }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Apple main queue did not complete")
	}
}

func (workspace *artifactWorkspaceFixture) eval(script string) {
	runApplePreviewMain(workspace.t, func() {
		workspace.page.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(script), objc.ID(0))
	})
}

func (workspace *artifactWorkspaceFixture) expect(event string) {
	workspace.t.Helper()
	select {
	case got := <-workspace.events:
		if got != event {
			workspace.t.Fatalf("workspace event = %q, want %q", got, event)
		}
	case <-workspace.ctx.Done():
		workspace.t.Fatalf("no workspace event %q", event)
	}
}

type rawArtifactDecision struct {
	stage string
	allow bool
}

type rawArtifactObserver struct {
	page         *dexAppleWebView
	bypassAction bool
	url          string
	checked      chan rawArtifactDecision
}

// The fixture independently exercises action and response using real WebKit
// arguments. For the response probe alone, simulate an action that reached the
// response without being caught by the earlier check.
var rawArtifactObservers = map[objc.ID]*rawArtifactObserver{}

var rawArtifactObserverClass = sync.OnceValues(func() (objc.Class, error) {
	return objc.RegisterClass("DexRawArtifactObserver", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: dexSel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: func(self objc.ID, sel objc.SEL, view, action, decision objc.ID) {
			o := rawArtifactObservers[self]
			if dexRequestURL(action.Send(dexSel("request"))) != o.url {
				dexNavigationAction(o.page.delegate, sel, view, action, decision)
				return
			}
			if o.bypassAction {
				dexDecide(decision, true)
				return
			}
			block := o.observe("action", decision)
			defer block.Release()
			dexNavigationAction(o.page.delegate, sel, view, action, objc.ID(block))
		}},
		{Cmd: dexSel("webView:decidePolicyForNavigationResponse:decisionHandler:"), Fn: func(self objc.ID, sel objc.SEL, view, result, decision objc.ID) {
			o := rawArtifactObservers[self]
			if dexGoString(result.Send(dexSel("response")).Send(dexSel("URL")).Send(dexSel("absoluteString"))) != o.url {
				dexNavigationResponse(o.page.delegate, sel, view, result, decision)
				return
			}
			block := o.observe("response", decision)
			defer block.Release()
			dexNavigationResponse(o.page.delegate, sel, view, result, objc.ID(block))
		}},
	})
})

func (o *rawArtifactObserver) observe(stage string, decision objc.ID) objc.Block {
	return objc.NewBlock(func(_ objc.Block, policy uintptr) {
		dexDecide(decision, policy == 1)
		o.checked <- rawArtifactDecision{stage: stage, allow: policy == 1}
	})
}

func (workspace *artifactWorkspaceFixture) checkRawNavigation() {
	t := workspace.t
	t.Helper()
	const legacy = "/api/bots/default/%61rtifacts/folder%2Fa%20file.html"
	var delegate objc.ID
	var registerErr error
	observer := &rawArtifactObserver{page: workspace.page, checked: make(chan rawArtifactDecision, 4)}
	runApplePreviewMain(t, func() {
		class, err := rawArtifactObserverClass()
		if err != nil {
			registerErr = err
			return
		}
		delegate = objc.ID(class).Send(dexSel("new"))
		rawArtifactObservers[delegate] = observer
		workspace.page.view.Send(dexSel("setNavigationDelegate:"), delegate)
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	t.Cleanup(func() {
		runApplePreviewMain(t, func() {
			workspace.page.view.Send(dexSel("setNavigationDelegate:"), workspace.page.delegate)
			delete(rawArtifactObservers, delegate)
			delegate.Send(dexSel("release"))
		})
	})
	for _, path := range []string{artifactProbeFixed, legacy} {
		for _, stage := range []string{"action", "response"} {
			runApplePreviewMain(t, func() {
				observer.url, observer.bypassAction = workspace.address+path, stage == "response"
				workspace.page.load(observer.url, http.MethodGet)
			})
			select {
			case got := <-observer.checked:
				if got != (rawArtifactDecision{stage: stage}) {
					t.Fatalf("%s %s: got %+v", stage, path, got)
				}
			case <-workspace.ctx.Done():
				t.Fatalf("missing %s decision for %s", stage, path)
			}
		}
	}
	workspace.eval(fmt.Sprintf(`fetch(%q).then(r=>r.text()).then(body=>webkit.messageHandlers.dexHost.postMessage(document.title+'|'+body));`, legacy))
	workspace.expect("Workspace|source bytes")
}

func (workspace *artifactWorkspaceFixture) checkPrivateResources(outsideScript string) {
	var before, after uint64
	runApplePreviewMain(workspace.t, func() { before = workspace.page.local.sequence })
	artifact := fmt.Sprintf(`<body><script>
 const origin = %[1]q;
 function add(tag, url) {
   const el = document.createElement(tag);
   const done = new Promise(resolve => { el.onload = () => resolve(true); el.onerror = () => resolve(false); });
   el.src = url;
   document.body.append(el);
   return done;
 }
 Promise.all([add('img', origin+'/private-probe/img'), add('script', origin+'/private-probe/script'), fetch(origin+'/private-probe/fetch').then(r=>r.ok,()=>false), add('script', %[2]q)])
   .then(outcomes => parent.postMessage([self.origin, ...outcomes, Boolean(window.loadedPrivate), Boolean(window.loadedExternal)].join('|'), '*'));
 </script>`, bridge.AppleOrigin, outsideScript)
	url := artifactPreviewPrefix + base64.StdEncoding.EncodeToString([]byte(artifact))
	workspace.eval(fmt.Sprintf(`window.addEventListener('message', e => { if (e.origin === 'null') webkit.messageHandlers.dexHost.postMessage(e.data); });
		const frame = document.createElement('iframe'); frame.sandbox = 'allow-scripts'; frame.src = %q; document.body.append(frame);`, url))
	workspace.expect("null|false|false|false|true|false|true")
	runApplePreviewMain(workspace.t, func() { after = workspace.page.local.sequence })
	if after != before {
		workspace.t.Errorf("Artifact preview advanced the private scheme task sequence from %d to %d", before, after)
	}
}
