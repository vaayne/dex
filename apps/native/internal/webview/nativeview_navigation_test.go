//go:build darwin && !tvos && !watchos

package webview

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/apps/native/internal/bridge"
	"github.com/recally-io/dex/apps/native/internal/inapp"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func TestUserWorkspaceUsesTheExactOrigin(t *testing.T) {
	t.Parallel()
	origin, _ := dexParseOrigin("https://dex.example")
	for candidate, want := range map[string]bool{
		"https://DEX.example:443/workspace": true,
		"https://dex.example:8443/":         false,
		"https://docs.dex.example/":         false,
		"http://dex.example:443/":           false,
		"https://guest@dex.example/":        false,
		"about:blank":                       false,
	} {
		got, _ := dexParseOrigin(candidate)
		if (got == origin) != want {
			t.Errorf("origin match for %q = %t, want %t", candidate, got == origin, want)
		}
	}
}

func TestUserWorkspaceStaysOnItsOrigin(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() == "" {
		t.Skip("A native Apple run is required")
	}
	// Both servers are loopback fixtures. Their ports make them distinct origins.
	var arrivals atomic.Int32
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrivals.Add(1)
		fmt.Fprint(w, "outside")
	}))
	t.Cleanup(outside.Close)
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/inside":
			http.Redirect(w, r, "/ready", http.StatusFound)
		case "/outside":
			http.Redirect(w, r, outside.URL, http.StatusFound)
		case "/outside-post":
			http.Redirect(w, r, outside.URL, http.StatusTemporaryRedirect)
		case "/popup":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<a id="info" href="%s" target="_blank">Information</a><script>document.getElementById('info').click()</script>`, outside.URL)
		case "/sign-in":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, "<p>Sign in to Dex</p>")
		case "/unavailable":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "<p>Service unavailable</p>")
		case "/frame-unavailable":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<iframe src="/unavailable"></iframe>`)
		default:
			fmt.Fprint(w, "ready")
		}
	}))
	t.Cleanup(inside.Close)

	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Navigation fixture"} })

	var page *dexAppleWebView
	var hostErr error
	events := make(chan string, 8)
	if err := dexOnAppleMain(func() {
		origin, _ := dexParseOrigin(inside.URL)
		page, hostErr = newDexAppleWebView(origin, uuid.Nil(), func(event string, _ any) {
			if event != "hostReset" {
				events <- event
			}
		})
		events <- "created"
	}); err != nil {
		t.Fatal(err)
	}
	wait := func(want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("navigation event = %q, want %q (outside requests: %d)", got, want, arrivals.Load())
			}
		case <-ctx.Done():
			t.Fatalf("waiting for %q: %v (outside requests: %d)", want, ctx.Err(), arrivals.Load())
		}
	}
	wait("created")
	if hostErr != nil {
		t.Fatal(hostErr)
	}
	t.Cleanup(func() {
		done := make(chan struct{})
		if err := dexOnAppleMain(func() { page.close(); close(done) }); err != nil {
			t.Error(err)
			return
		}
		<-done
	})
	load := func(raw, method string) {
		t.Helper()
		if err := dexOnAppleMain(func() { page.load(raw, method) }); err != nil {
			t.Fatal(err)
		}
	}

	load(inside.URL+"/inside", http.MethodGet)
	wait("finished")
	load(inside.URL+"/outside", http.MethodGet)
	wait("blocked")
	load(inside.URL+"/outside-post", http.MethodPost)
	wait("blocked")
	load(outside.URL, http.MethodPost)
	wait("blocked")
	load(inside.URL+"/popup", http.MethodGet)
	wait("finished")

	// Only a server error in the main document triggers workspace recovery.
	load(inside.URL+"/sign-in", http.MethodGet)
	wait("finished")
	load(inside.URL+"/frame-unavailable", http.MethodGet)
	wait("finished")
	load(inside.URL+"/unavailable", http.MethodGet)
	wait("failure")
	load(inside.URL+"/ready", http.MethodGet)
	wait("finished")
	if got := arrivals.Load(); got != 0 {
		t.Fatalf("outside origin received %d requests, want zero", got)
	}
}

func TestUserGetsHostEventsInTheRemoteWebView(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() == "" {
		t.Skip("A native Apple run is required")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			fmt.Fprint(w, `<script>webkit.messageHandlers.dexHost.postMessage('iframe')</script>`)
			return
		}
		fmt.Fprint(w, `<iframe src="/frame"></iframe><script>
			const post = (value) => webkit.messageHandlers.dexHost.postMessage(value);
			window.addEventListener('dex-native-share', (event) => post(JSON.stringify([event.detail, window.remoteEvalRan])));
			window.addEventListener('load', () => {
				post(JSON.stringify({op: 'windowDrag'}));
				post(JSON.stringify({op: 'windowTitleBarDoubleClick'}));
				post(navigator.userAgent.includes('DexWorkspace/1 DexPlatform/macOS') && !webkit.messageHandlers.dexLocal ? 'ready' : 'bad bridge');
			});
		</script>`)
	}))
	t.Cleanup(server.Close)
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Host bridge fixture"} })

	var page *dexAppleWebView
	onMain := func(fn func()) {
		t.Helper()
		if err := dexOnAppleMain(fn); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan string, 16)
	onMain(func() {
		origin, _ := dexParseOrigin(server.URL)
		var err error
		page, err = newDexAppleWebView(origin, uuid.Nil(), func(name string, value any) {
			if name == "hostMessage" {
				events <- value.(string)
			} else if name != "finished" {
				events <- name
			}
		})
		if err != nil {
			events <- err.Error()
			return
		}
		page.load(server.URL, http.MethodGet)
	})
	t.Cleanup(func() {
		done := make(chan struct{})
		onMain(func() {
			if page != nil {
				page.close()
			}
			close(done)
		})
		<-done
	})
	wait := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("host event = %q, want %q", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("did not get host event %q", want)
		}
	}
	wait("hostReset")
	wait("ready")
	const text = `"}); window.remoteEvalRan = true; //`
	raw, err := json.Marshal(map[string]string{"name": "dex-native-share", "detail": text})
	if err != nil {
		t.Fatal(err)
	}
	onMain(func() {
		page.command("eval", "window.remoteEvalRan = true")
		page.command("hostEvent", string(raw))
	})
	want, err := json.Marshal([]any{text, nil})
	if err != nil {
		t.Fatal(err)
	}
	wait(string(want))
	onMain(func() { page.view.Send(dexSel("reload")) })
	wait("hostReset")
	wait("ready")
}

func TestMacWebViewOpenPanelDeliversSelectedFile(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "macos" {
		t.Skip("A native macOS run is required")
	}

	// Given a workspace with a file input and a file on disk.
	const contents = "A file picked for Dex"
	path := filepath.Join(t.TempDir(), "picked file.txt")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	selection, err := json.Marshal([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<input id="f" type="file" multiple><script>
			const f = document.getElementById('f');
			const post = (value) => webkit.messageHandlers.dexHost.postMessage(value);
			f.addEventListener('change', async () => post(f.files[0].name + ': ' + await f.files[0].text()));
			f.addEventListener('cancel', () => post('cancelled'));
		</script>`)
	}))
	t.Cleanup(server.Close)
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "File picker fixture"} })

	var page *dexAppleWebView
	events := make(chan string, 16)
	onMain := func(fn func()) {
		t.Helper()
		if err := dexOnAppleMain(fn); err != nil {
			t.Fatal(err)
		}
	}
	onMain(func() {
		origin, _ := dexParseOrigin(server.URL)
		var err error
		page, err = newDexAppleWebView(origin, uuid.Nil(), func(name string, data any) {
			switch name {
			case "hostMessage":
				events <- data.(string)
			case "openPanel":
				events <- fmt.Sprintf("openPanel: multiple=%t", data)
			default:
				events <- name
			}
		})
		if err != nil {
			events <- err.Error()
			return
		}
		page.load(server.URL, http.MethodGet)
	})
	t.Cleanup(func() {
		done := make(chan struct{})
		onMain(func() {
			if page != nil {
				page.close()
			}
			close(done)
		})
		<-done
	})
	wait := func(want string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case got := <-events:
				if got == want {
					return
				}
				// The old page can receive its cancellation before the new page loads.
				if got != "cancelled" || want != "finished" {
					t.Fatalf("WebKit event = %q, want %q", got, want)
				}
			case <-deadline:
				t.Fatalf("did not get WebKit event %q", want)
			}
		}
	}
	click := func() {
		onMain(func() {
			page.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString("document.getElementById('f').click()"), objc.ID(0))
		})
	}
	pick := func() { click(); wait("openPanel: multiple=true") }
	result := func(raw string) { onMain(func() { page.command("openPanelResult", raw) }) }
	wait("hostReset")
	wait("finished")

	// When the picker returns a file, then the page receives its name and contents.
	pick()
	result(string(selection))
	wait(filepath.Base(path) + ": " + contents)

	// When the page reloads with a picker open, then its late result cannot select a file.
	pick()
	onMain(func() { page.view.Send(dexSel("reload")) })
	wait("hostReset")
	wait("finished")
	click()
	wait("cancelled")
	result(string(selection))
	pick()
	result("[]")
	wait("cancelled")

	// The user can pick again after cancellation, including before the view closes.
	pick()
}

func TestUserWindowDoubleClickNeedsMergedChromeAndRecentMouseInput(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("A native macOS run is required")
	}
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Window fixture"} })

	result := make(chan error, 1)
	if err := dexOnAppleMain(func() {
		result <- func() error {
			// Set a process-only action so the check does not depend on the user's preference.
			defaults := dexClass("NSUserDefaults").Send(dexSel("standardUserDefaults"))
			domain := dexNSString("NSArgumentDomain")
			previous := defaults.Send(dexSel("volatileDomainForName:"), domain)
			values := previous.Send(dexSel("mutableCopy"))
			defer values.Send(dexSel("release"))
			values.Send(dexSel("setObject:forKey:"), dexNSString("Zoom"), dexNSString("AppleActionOnDoubleClick"))
			defaults.Send(dexSel("setVolatileDomain:forName:"), values, domain)
			defer defaults.Send(dexSel("setVolatileDomain:forName:"), previous, domain)

			const titledResizable = 1 | 8
			win := dexClass("NSWindow").Send(dexSel("alloc")).Send(dexSel("initWithContentRect:styleMask:backing:defer:"),
				dexRect{X: 80, Y: 100, Width: 340, Height: 230}, uint(titledResizable), uint(2), false)
			defer win.Send(dexSel("release"))
			page := dexAppleWebView{view: win.Send(dexSel("contentView"))}
			frame := func() dexRect { return objc.Send[dexRect](win, dexSel("frame")) }
			original := frame()
			const op = `{"op":"windowTitleBarDoubleClick"}`

			page.lastDoubleClickAt = time.Now()
			page.handleWindowMessage(op)
			if frame() != original {
				return fmt.Errorf("the script changed a standard window's frame")
			}
			win.Send(dexSel("setTitlebarAppearsTransparent:"), true)
			for _, at := range []time.Time{{}, time.Now().Add(-time.Second)} {
				page.lastDoubleClickAt = at
				page.handleWindowMessage(op)
				if frame() != original {
					return fmt.Errorf("the script changed the frame without recent mouse input")
				}
			}
			page.lastDoubleClickAt = time.Now()
			page.handleWindowMessage(op)
			zoomed := frame()
			if zoomed == original {
				return fmt.Errorf("a recent double-click did not zoom the merged window")
			}
			page.handleWindowMessage(op)
			if frame() != zoomed {
				return fmt.Errorf("the script reused the same double-click")
			}
			return nil
		}()
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not get the macOS window result")
	}
}

func TestUserOpensLocalWorkspaceInWebKit(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() == "" {
		t.Skip("A native Apple run is required")
	}
	instance, err := inapp.Start(t.Context(), inapp.Config{DataDir: t.TempDir(), Mobile: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	local := bridge.New(instance.Handler())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Local workspace fixture"} })
	await := func(result <-chan string) string {
		t.Helper()
		select {
		case value := <-result:
			return value
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return ""
		}
	}
	var page *dexAppleWebView
	var hostErr error
	loaded := make(chan string, 4)
	webReady, handoff := make(chan string, 4), make(chan string, 4)
	if err := dexOnAppleMain(func() {
		origin, _ := dexParseOrigin(bridge.AppleOrigin)
		page, hostErr = newDexAppleWebView(origin, uuid.Nil(), func(event string, data any) {
			switch event {
			case "localMessage", "localStatic":
				local.HandleMessage(ctx, data.(string), event == "localStatic", func(command string, value any) {
					if err := dexOnAppleMain(func() {
						if ctx.Err() == nil {
							page.command(command, value.(string))
						}
					}); err != nil {
						t.Error(err)
					}
				})
			case "finished", "failure", "blocked":
				loaded <- event
			case "hostMessage":
				var msg struct {
					Op       string `json:"op"`
					Embedded bool   `json:"embedded"`
					Route    string `json:"route"`
				}
				if raw, ok := data.(string); ok && json.Unmarshal([]byte(raw), &msg) == nil {
					if msg.Op == "ready" && msg.Embedded {
						webReady <- "ready"
					}
					if msg.Op == "openNativeRoute" {
						handoff <- msg.Route
					}
				}
			}
		}, true)
		loaded <- "created"
		if hostErr == nil {
			page.loadWorkspace(bridge.AppleOrigin, Config{Origin: LocalTarget, InitialPath: "/settings/providers", Embedded: true})
		}
	}); err != nil {
		t.Fatal(err)
	}
	if got := await(loaded); got != "created" || hostErr != nil {
		t.Fatalf("create local WebView: %s, %v", got, hostErr)
	}
	t.Cleanup(func() {
		done := make(chan struct{})
		if err := dexOnAppleMain(func() { page.close(); close(done) }); err != nil {
			t.Error(err)
			return
		}
		<-done
	})
	if got := await(loaded); got != "finished" {
		t.Fatalf("load local WebView: %s", got)
	}
	await(webReady)

	// The embedded React module must boot, and the document-start shim must
	// handle a Request and deliver a named SSE event before the stream ends.
	script := `(() => {
		window.localTestResult = "started";
		fetch(new Request("/api/health")).then(async response => {
			if (!response.ok) throw new Error("health status " + response.status);
			window.localTestResult = "health ok";
			const path = "/api/bots/default/uploads";
			const form = new FormData();
			form.append("file", new Blob([new Uint8Array([0, 255, 128])]), "test.bin");
			const uploaded = await fetch(path, { method: "POST", body: form });
			if (uploaded.status !== 201) throw new Error("upload status " + uploaded.status);
			const downloaded = await fetch(path + "/" + (await uploaded.json()).id);
			if (String(new Uint8Array(await downloaded.arrayBuffer())) !== "0,255,128") throw new Error("wrong file bytes");
			const source = new EventSource("/api/events/stream");
			source.addEventListener("ready", () => {
				source.close();
				window.localTestResult = "sse ready";
			});
			source.onerror = () => { window.localTestResult = "sse failed"; };
		}).catch(error => { window.localTestResult = String(error); });
	})()`
	if err := dexOnAppleMain(func() { page.command("eval", script) }); err != nil {
		t.Fatal(err)
	}
	query := func() string {
		result := make(chan string, 1)
		if err := dexOnAppleMain(func() {
			block := objc.NewBlock(func(_ objc.Block, value, err objc.ID) {
				if err != 0 {
					result <- dexGoString(err.Send(dexSel("localizedDescription")))
					return
				}
				result <- dexGoString(value)
			})
			defer block.Release()
			page.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(`window.localTestResult + "|" + location.pathname + location.search + "|" + !!document.querySelector("#main")`), block)
		}); err != nil {
			t.Fatal(err)
		}
		return await(result)
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		got := query()
		if got == "sse ready|/settings/providers|true" {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("local WebView did not load React, fetch, and stream: %q", got)
		}
	}
	if err := dexOnAppleMain(func() {
		page.command("hostEvent", `{"name":"dex-native-navigate","detail":"/integrations?section=skills"}`)
	}); err != nil {
		t.Fatal(err)
	}
	for {
		got := query()
		if got == "sse ready|/integrations?section=skills|true" {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("the live pane did not receive its new route: %q", got)
		}
	}
	if err := dexOnAppleMain(func() { page.command("hostEvent", `{"name":"dex-native-navigate","detail":"/board?bot=default"}`) }); err != nil {
		t.Fatal(err)
	}
	for {
		if got := query(); got == "sse ready|/board?bot=default|true" {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("the canvas did not navigate to Board")
		}
	}
	if err := dexOnAppleMain(func() {
		page.command("hostEvent", `{"name":"dex-native-navigate","detail":"/b/default/sessions"}`)
	}); err != nil {
		t.Fatal(err)
	}
	if got := await(handoff); got != "/b/default/sessions" {
		t.Fatalf("native handoff = %q", got)
	}
	if got := query(); got != "sse ready|/board?bot=default|true" {
		t.Fatalf("the pane navigated to a native route: %q", got)
	}
}

func TestUserBootstrapsIsolatedWebKitSignInAndForgetsIt(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() == "" {
		t.Skip("A native Apple run is required")
	}
	const token = "fixture-auth-token"
	seen := make(chan bool, 10)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/settings/providers" || r.URL.Query().Get("fixture") != "one" {
			t.Errorf("loaded path %q", r.URL.RequestURI())
		}
		if !strings.Contains(r.UserAgent(), " DexEmbedded/1") {
			t.Error("the WebView did not announce embedded mode")
		}
		cookie, _ := r.Cookie("dex_session")
		seen <- cookie != nil && cookie.Value == token
		fmt.Fprint(w, "ready")
	})
	first := httptest.NewServer(handler)
	second := httptest.NewServer(handler)
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Website data fixture"} })

	var view *dexAppleWebView
	main := func(fn func()) {
		t.Helper()
		done := make(chan struct{})
		if err := dexOnAppleMain(func() { fn(); close(done) }); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Apple main queue did not complete")
		}
	}
	remove := func(origin string) error {
		done := make(chan error, 1)
		main(func() { dexRemoveStore(dexStoreID(origin), func(err error) { done <- err }) })
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			return fmt.Errorf("WebKit did not finish removing the fixture data store")
		}
	}
	t.Cleanup(func() {
		main(func() {
			if view != nil {
				view.close()
			}
		})
		if err := remove(first.URL); err != nil {
			t.Error(err)
		}
		if err := remove(second.URL); err != nil {
			t.Error(err)
		}
	})
	load := func(originURL, token string) {
		t.Helper()
		const path = "/settings/providers?fixture=one"
		events := make(chan string, 2)
		var err error
		main(func() {
			if view != nil {
				view.close()
			}
			origin, _ := dexParseOrigin(originURL)
			view, err = newDexAppleWebView(origin, dexStoreID(originURL), func(event string, _ any) {
				if event != "hostReset" {
					events <- event
				}
			}, true)
			if err == nil {
				view.loadWorkspace(originURL, Config{Origin: originURL, InitialPath: path, AuthToken: token, Embedded: true})
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-events:
			if event != "finished" {
				t.Fatalf("load %s: event = %q, want finished", path, event)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("load %s timed out", path)
		}
	}
	check := func(originURL, cookie string, want bool) {
		t.Helper()
		load(originURL, cookie)
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("fixture cookie present = %t, want %t", got, want)
			}
		default:
			t.Fatal("server did not see the check request")
		}
	}

	// The first navigation starts only after WebKit accepts the cookie.
	check(first.URL, token, true)
	type cookieAttributes struct {
		domain, sameSite string
		httpOnly         bool
	}
	attributes := make(chan cookieAttributes, 1)
	main(func() {
		store := view.view.Send(dexSel("configuration")).Send(dexSel("websiteDataStore")).Send(dexSel("httpCookieStore"))
		complete := objc.NewBlock(func(_ objc.Block, cookies objc.ID) {
			c := cookies.Send(dexSel("firstObject"))
			attributes <- cookieAttributes{domain: dexGoString(c.Send(dexSel("domain"))),
				sameSite: dexGoString(c.Send(dexSel("sameSitePolicy"))), httpOnly: objc.Send[bool](c, dexSel("isHTTPOnly"))}
		})
		defer complete.Release()
		store.Send(dexSel("getAllCookies:"), complete)
	})
	select {
	case got := <-attributes:
		if got.domain != "127.0.0.1" || !got.httpOnly || !strings.EqualFold(got.sameSite, "strict") {
			t.Fatalf("cookie attributes = %+v; want host-only, HttpOnly and SameSite=Strict", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WebKit did not report cookie attributes")
	}
	check(second.URL, "", false)
	if err := remove(first.URL); err != nil {
		t.Fatal(err)
	}
	check(first.URL, "", false)
}
