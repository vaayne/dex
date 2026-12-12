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

func TestUserRunsInlineArtifactsInAppleWorkspace(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "macos" {
		t.Skip("requires real macOS WebKit")
	}
	for _, mode := range []string{"RemoteAuthenticated", "RemoteLoopback", "Local"} {
		t.Run(mode, func(t *testing.T) {
			var arrivals atomic.Int32
			outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { arrivals.Add(1) }))
			t.Cleanup(outside.Close)
			const token = "fixture-auth-token"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/" {
					arrivals.Add(1)
					http.NotFound(w, r)
					return
				}
				if mode != "Local" && (!strings.Contains(r.UserAgent(), " "+artifactPreviewUA) || !strings.Contains(r.UserAgent(), " "+artifactViewerUA)) {
					t.Error("workspace request lacks Apple preview capability")
				}
				if mode == "RemoteAuthenticated" {
					if cookie, err := r.Cookie("dex_session"); err != nil || cookie.Value != token {
						t.Error("workspace authentication cookie absent")
					}
				}
				w.Header().Set("Content-Security-Policy", "frame-src data:")
				w.Header().Set("Set-Cookie", "fixture=workspace; Path=/")
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<title>Workspace</title><body>Workspace</body>`)
			}))
			t.Cleanup(server.Close)
			config := Config{Origin: server.URL, InitialPath: "/", Embedded: true}
			if mode == "RemoteAuthenticated" {
				config.AuthToken = token
			}
			if mode == "Local" {
				config.Origin = LocalTarget
			}
			workspace := startArtifactWorkspace(t, config, server.Config.Handler)
			if mode != "Local" {
				workspace.eval(`webkit.messageHandlers.dexHost.postMessage(document.cookie.includes('fixture=workspace') ? 'has workspace cookie' : 'missing workspace cookie');`)
				workspace.expect("has workspace cookie")
			}
			body := fmt.Sprintf(`<body><input type="file" id="file"><script>
			const base = %[1]q, workspace = %[2]q;
			try { webkit.messageHandlers.dexHost.postMessage('untrusted dexHost'); } catch (_) {}
			try { webkit.messageHandlers.dexLocal.postMessage('untrusted dexLocal'); } catch (_) {}
			let hasCookies = false; try { hasCookies = document.cookie.includes('fixture='); } catch (_) {}
			window.open(base+'/popup'); document.getElementById('file').click();
			parent.postMessage(['ran', self.origin, hasCookies].join('|'), '*');
			location.href = workspace+'/navigate';</script>`, outside.URL, workspace.address)
			const ready = `const post = value => webkit.messageHandlers.dexHost.postMessage(value);
				window.addEventListener('message', event => { if (event.origin === 'null' && String(event.data).startsWith('ran|')) post(event.data); });
				const f = document.createElement('iframe'); f.sandbox = 'allow-scripts'; f.referrerPolicy = 'no-referrer';`
			workspace.eval(ready + fmt.Sprintf(`f.src = %q; document.body.append(f);`, artifactPreviewPrefix+base64.StdEncoding.EncodeToString([]byte(body))))
			workspace.expect("ran|null|false")
			workspace.eval(`post('still-in-workspace:'+document.title)`)
			workspace.expect("still-in-workspace:Workspace")
			const same = `<script>parent.postMessage('identical HTML ran', '*')</script>`
			data := artifactPreviewPrefix + base64.StdEncoding.EncodeToString([]byte(same))
			workspace.eval(fmt.Sprintf(`const sourceFrames = new Map();
				window.addEventListener('message', event => {
					if (event.origin === 'null' && event.data === 'identical HTML ran' && sourceFrames.has(event.source)) {
						post('identical frame:' + sourceFrames.get(event.source));
					}
				}, true);
				for (const name of ['one','two']) {
					const frame = document.createElement('iframe');
					frame.sandbox = 'allow-scripts'; frame.src = %q;
					document.body.append(frame); sourceFrames.set(frame.contentWindow, name);
				}`, data))
			both := map[string]bool{"identical frame:one": true, "identical frame:two": true}
			for range 2 {
				select {
				case got := <-workspace.events:
					if !both[got] {
						t.Fatalf("expected both separate frames to execute identical HTML: %q", got)
					}
					delete(both, got)
				case <-workspace.ctx.Done():
					t.Fatalf("identical simultaneous frames not executed: %v", both)
				}
			}
			if n := arrivals.Load(); n != 0 {
				t.Fatalf("artifact made %d navigation requests to workspace or outside HTTP fixtures", n)
			}
		})
	}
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
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Apple workspace fixture"} })
	result := make(chan error, 1)
	fixture.main(func() {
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
	t.Cleanup(func() { fixture.main(fixture.page.close) })
	fixture.expect("finished")
	return fixture
}

func (f *artifactWorkspaceFixture) main(fn func()) {
	f.t.Helper()
	done := make(chan struct{})
	if err := dexOnAppleMain(func() { defer close(done); fn() }); err != nil {
		f.t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		f.t.Fatal("Apple main queue did not complete")
	}
}

func (f *artifactWorkspaceFixture) eval(script string) {
	f.main(func() {
		f.page.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(script), objc.ID(0))
	})
}

func (f *artifactWorkspaceFixture) expect(event string) {
	f.t.Helper()
	select {
	case got := <-f.events:
		if got != event {
			f.t.Fatalf("workspace event = %q, want %q", got, event)
		}
	case <-f.ctx.Done():
		f.t.Fatalf("no workspace event %q", event)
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

func TestUserCannotNavigateAppleWorkspaceToRawArtifactBytes(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "macos" {
		t.Skip("requires real macOS WebKit")
	}
	const fixed = "/api/artifacts/49b8a932-8c61-403e-bed5-ed911758f919/versions/1"
	const legacy = "/api/bots/default/%61rtifacts/folder%2Fa%20file.html"
	for _, mode := range []string{"Remote", "Local"} {
		t.Run(mode, func(t *testing.T) {
			var apiHits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					w.Header().Set("Content-Type", "text/html")
					fmt.Fprint(w, `<title>Workspace</title>`)
					return
				}
				apiHits.Add(1)
				w.Header().Set("Content-Type", "image/png") // Local bridge must not preempt the response veto.
				fmt.Fprint(w, "source bytes")
			}))
			t.Cleanup(server.Close)
			config := Config{Origin: server.URL, InitialPath: "/"} // No inline capability, just like older iOS.
			if mode == "Local" {
				config.Origin = LocalTarget
			}
			workspace := startArtifactWorkspace(t, config, server.Config.Handler)
			var delegate objc.ID
			var registerErr error
			observer := &rawArtifactObserver{page: workspace.page, checked: make(chan rawArtifactDecision, 4)}
			workspace.main(func() {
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
				workspace.main(func() {
					workspace.page.view.Send(dexSel("setNavigationDelegate:"), workspace.page.delegate)
					delete(rawArtifactObservers, delegate)
					delegate.Send(dexSel("release"))
				})
			})
			for _, path := range []string{fixed, legacy} {
				for _, stage := range []string{"action", "response"} {
					workspace.main(func() {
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
			if hits := apiHits.Load(); hits != 2 {
				t.Fatalf("raw action reached API or response probe was skipped: %d, want 2", hits)
			}
			workspace.eval(fmt.Sprintf(`fetch(%q).then(r=>r.text()).then(body=>webkit.messageHandlers.dexHost.postMessage(document.title+'|'+body));`, fixed))
			workspace.expect("Workspace|source bytes")
		})
	}
}

func TestUserLocalPreviewCannotLoadPrivateSchemeResources(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "macos" {
		t.Skip("requires real macOS WebKit")
	}
	var privateHits, mainImageHits, workspaceImageHits, workspaceScriptHits, externalScriptHits atomic.Int32
	const artifactImagePath = "/api/artifacts/49b8a932-8c61-403e-bed5-ed911758f919/versions/1"
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		externalScriptHits.Add(1)
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, `window.loadedExternal = true;`)
	}))
	t.Cleanup(outside.Close)
	const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO3+HeQAAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<title>Workspace</title><script src="/assets/normal.js"></script><body><img id="workspace-png" src=%q onload="window.workspacePNGLoaded = true"></body>`, artifactImagePath)
		case r.URL.Path == "/assets/normal.js":
			workspaceScriptHits.Add(1)
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `window.workspaceScript = true;`)
		case r.URL.Path == "/ordinary.png" || r.URL.Path == artifactImagePath:
			if r.URL.Path == artifactImagePath {
				workspaceImageHits.Add(1)
			} else {
				mainImageHits.Add(1)
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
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
			http.NotFound(w, r)
		}
	})
	workspace := startArtifactWorkspace(t, Config{Origin: LocalTarget, InitialPath: "/", Embedded: true}, local)
	workspace.eval(`webkit.messageHandlers.dexHost.postMessage(['workspace', window.workspaceScript,
		window.workspacePNGLoaded, document.getElementById('workspace-png').naturalWidth].join('|'));`)
	workspace.expect("workspace|true|true|1")
	var before, after uint64
	workspace.main(func() { before = workspace.page.local.sequence })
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
 </script>`, bridge.AppleOrigin, outside.URL)
	url := artifactPreviewPrefix + base64.StdEncoding.EncodeToString([]byte(artifact))
	workspace.eval(fmt.Sprintf(`window.addEventListener('message', e => { if (e.origin === 'null') webkit.messageHandlers.dexHost.postMessage(e.data); });
		const frame = document.createElement('iframe'); frame.sandbox = 'allow-scripts'; frame.src = %q; document.body.append(frame);`, url))
	workspace.expect("null|false|false|false|true|false|true")
	workspace.main(func() { after = workspace.page.local.sequence })
	if after != before {
		t.Errorf("Artifact preview advanced the private scheme task sequence from %d to %d", before, after)
	}
	if got := privateHits.Load(); got != 0 {
		t.Fatalf("Artifact preview reached the private handler %d times", got)
	}
	if workspaceScriptHits.Load() != 1 || workspaceImageHits.Load() != 1 || externalScriptHits.Load() != 1 {
		t.Fatalf("workspace script, workspace Artifact PNG, external script hits: %d, %d, %d", workspaceScriptHits.Load(), workspaceImageHits.Load(), externalScriptHits.Load())
	}
	workspace.main(func() { workspace.page.load(bridge.AppleOrigin+"/ordinary.png", http.MethodGet) })
	workspace.expect("finished")
	if mainImageHits.Load() != 1 {
		t.Fatalf("ordinary top-level PNG requested %d times", mainImageHits.Load())
	}
}
