package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUserGetsCurrentContextOnlyFromReadyWorkspace(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test supplies system events to the headless host.")
	}
	for _, tc := range []struct {
		name     string
		platform core.OS
		idiom    core.Idiom
		width    core.Points
	}{
		{"mac", core.OSMacOS, core.IdiomDesktop, 800},
		{"iphone", core.OSIOS, core.IdiomPhone, 390},
		{"ipad", core.OSIOS, core.IdiomTablet, 800},
		{"androidPhone", core.OSAndroid, core.IdiomPhone, 390},
		{"androidTablet", core.OSAndroid, core.IdiomTablet, 800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEX_DATA_DIR", t.TempDir())
			env := core.Environment{OS: tc.platform, Idiom: tc.idiom, SafeArea: core.Edges{Top: 47, Bottom: 34, Left: 11.5}}
			env.OSVersion.Major = 19
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				if err := cx.Storage().SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
					t.Fatal(err)
				}
				return root(cx)
			}, nsgotest.Environment(env), nsgotest.Size(tc.width, 860))
			const web = "id:dex-workspace"
			app.WaitFor("id:workspace-shell", 15*time.Second)
			app.FindMounted(web)
			contextEvents := func() []string {
				var events []string
				for _, command := range app.FindMounted(web).NativeCommands {
					var event struct {
						Name   string         `json:"name"`
						Detail jsontext.Value `json:"detail"`
					}
					if raw, ok := command.Args.(string); ok && json.Unmarshal([]byte(raw), &event) == nil &&
						(event.Name == "dex-native-window-focus" || event.Name == "dex-native-geometry") {
						events = append(events, event.Name+" "+string(event.Detail))
					}
				}
				return events
			}
			assertEvents := func(want ...string) {
				t.Helper()
				if got := contextEvents(); !slices.Equal(got, want) {
					t.Fatalf("Web context = %v, want %v", got, want)
				}
			}
			focus := func(value any) { app.Emit(web, "windowFocus", value) }
			ready := func() { app.Emit(web, "hostMessage", `{"op":"ready","embedded":false}`) }

			// Given a page that has not announced readiness, keep system events native.
			focus(true)
			assertEvents()
			ready()
			if webCommandCount(app, "dex-native-oauth", "true") != 1 {
				t.Fatal("expected OAuth support after embedded ready")
			}
			mac := tc.platform == core.OSMacOS
			android := tc.platform == core.OSAndroid
			geometry := hostCapabilitiesPayload{
				Touch: !mac, DynamicType: 1,
				Top: 47, Bottom: 34, Left: 11.5,
				RevealArtifact: mac, SameDeviceDesktop: mac, DirectDesktopExternal: android, ArtifactViewer: true,
				SwitchWorkspace: true, LocalWorkspace: true,
				EmbeddedDesktopViewer: true, TailRemoteRecall: android || tc.platform == core.OSIOS,
				NativeArtifactDownload: true, NativeOAuth: true,
			}
			snapshot := func() string {
				detail, err := json.Marshal(geometry)
				if err != nil {
					t.Fatal(err)
				}
				return "dex-native-geometry " + string(detail)
			}
			var want []string
			if mac {
				want = append(want, "dex-native-window-focus true")
			}
			want = append(want, snapshot())
			assertEvents(want...)
			if mac {
				focus(false)
				focus(nil)
				want = append(want, "dex-native-window-focus false", "dex-native-window-focus null")
			}
			env.KeyboardHeight, env.FontScale = 291, 1.25
			app.SetEnvironment(env)
			geometry.Keyboard, geometry.DynamicType = 291, 1.25
			want = append(want, snapshot())
			assertEvents(want...)

			app.Emit(web, "hostReset", nil)
			focus(true)
			env.KeyboardHeight = 0
			app.SetEnvironment(env)
			assertEvents(want...)
			ready()
			geometry.Keyboard = 0
			if mac {
				want = append(want, "dex-native-window-focus true")
			}
			want = append(want, snapshot())
			assertEvents(want...)

			// A new page token can trigger another handshake without a navigation.
			ready()
			if mac {
				want = append(want, "dex-native-window-focus true")
			}
			assertEvents(append(want, snapshot())...)
			// Confirm platform field is emitted in dex-native-app-info.
			foundPlatform := false
			for _, command := range app.FindMounted(web).NativeCommands {
				var event struct {
					Name   string         `json:"name"`
					Detail jsontext.Value `json:"detail"`
				}
				if raw, ok := command.Args.(string); ok && json.Unmarshal([]byte(raw), &event) == nil &&
					event.Name == "dex-native-app-info" && strings.Contains(string(event.Detail), `"platform"`) {
					foundPlatform = true
				}
			}
			if !foundPlatform {
				t.Fatal("expected platform in dex-native-app-info")
			}
		})
	}
}

func TestUserCompletesMcpOAuthInTheSystemBrowser(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test supplies browser responses to the headless host.")
	}
	var receive func(string, string)
	type result struct{ Nonce, Status, Error string }
	var results []result
	browser := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{target: "https://dex.example", send: func(name string, detail any) {
			if name == "dex-native-oauth-result" {
				raw, err := json.Marshal(detail)
				if err != nil {
					t.Error(err)
					return
				}
				var reply result
				if err := json.Unmarshal(raw, &reply, json.MatchCaseInsensitiveNames(true)); err != nil {
					t.Error(err)
					return
				}
				results = append(results, reply)
			}
		}}
		host.setReady(true)
		receive = func(target, nonce string) {
			host.startOAuth(cx, nil, hostMessage{URL: target, Nonce: nonce})
		}
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	const start = "https://DEX.example:443/mcp/oauth/start?ticket="
	const callback = "dex-workspace:/mcp/oauth/callback"
	wantResult := func(nonce, status, message string) {
		t.Helper()
		if len(results) != 1 || results[0] != (result{nonce, status, message}) {
			t.Fatalf("OAuth results = %+v, want {%s %s %s}", results, nonce, status, message)
		}
		results = nil
	}
	// The host must not open pages outside the current workspace's OAuth entry point.
	for _, invalid := range []string{
		"https://other.example/mcp/oauth/start?ticket=A", "https://dex.example:444/mcp/oauth/start?ticket=A",
		"https://dex.example/mcp/oauth/callback?ticket=A", start, start + "A&ticket=B",
	} {
		browser.Post(func() { receive(invalid, "invalid") })
		browser.Settle()
		wantResult("invalid", "error", "Invalid MCP authorization request.")
	}
	if len(browser.AuthSessions) != 0 {
		t.Fatal("an invalid start URL opened the system browser")
	}

	// When the owner starts B while A is open, A resolves and B keeps its callback.
	browser.Post(func() { receive(start+"A", "A") })
	browser.Settle()
	if len(browser.AuthSessions) != 1 || browser.AuthSessions[0].URL != start+"A" || browser.AuthSessions[0].Redirect != callback || len(results) != 0 {
		t.Fatalf("session A did not open and wait: %+v, results %+v", browser.AuthSessions, results)
	}
	browser.AuthAnswer = func(session nsgotest.AuthSession) (string, error) {
		if session.URL != start+"B" {
			t.Errorf("session B opened %q", session.URL)
		}
		return callback + "?nonce=B&status=ok", nil
	}
	browser.Post(func() { receive(start+"B", "B") })
	browser.Settle()
	if len(browser.AuthSessions) != 2 || !browser.AuthSessions[0].Cancelled || !slices.Equal(results, []result{{Nonce: "A", Status: "cancelled"}, {Nonce: "B", Status: "ok"}}) {
		t.Fatalf("replacement results = %+v, sessions = %+v", results, browser.AuthSessions)
	}
	results = nil

	// The system can deliver any URL with the app scheme. Reject any mismatched result.
	const incomplete = "MCP authorization did not complete; return to Integrations and try again"
	for _, tc := range []struct {
		callback string
		err      error
		status   string
		message  string
	}{
		{"dex-workspace://settings?nonce=C&status=ok", nil, "error", incomplete},
		{"dex-workspace:/settings?nonce=C&status=ok", nil, "error", incomplete},
		{"other:/mcp/oauth/callback?nonce=C&status=ok", nil, "error", incomplete},
		{"dex-workspace://wrong/mcp/oauth/callback?nonce=C&status=ok", nil, "error", incomplete},
		{callback + "?nonce=B&status=ok", nil, "error", incomplete},
		{callback + "?nonce=C&status=unknown", nil, "error", incomplete},
		{callback + "?nonce=C&status=cancelled", nil, "cancelled", ""},
		{callback + "?nonce=C&status=error&error=" + url.QueryEscape("Provider error."), nil, "error", "Provider error."},
		{"", core.AuthCancelled, "cancelled", ""},
		{"", core.AuthTimeout, "error", "Authorization timed out."},
		{"", core.AuthFailed, "error", "Could not open browser authorization."},
	} {
		browser.AuthAnswer = func(nsgotest.AuthSession) (string, error) { return tc.callback, tc.err }
		browser.Post(func() { receive(start+"C", "C") })
		browser.Settle()
		wantResult("C", tc.status, tc.message)
	}
}

func TestUserGetsPendingShareOnlyForReadyWorkspace(t *testing.T) {
	t.Parallel()
	var texts, routes []string
	send := func(name string, detail any) {
		switch name {
		case "dex-native-share":
			texts = append(texts, detail.(sharedDraft).Text)
		case "dex-native-navigate":
			routes = append(routes, detail.(string))
		default:
			t.Fatalf("unexpected event %q", name)
		}
	}
	host := workspaceHost{target: "local", send: send}
	host.queueShare(host.generation, sharedDraft{Text: "held for sign-in"})
	if len(texts) != 0 {
		t.Fatal("share was sent before the shell was ready")
	}
	host.setReady(true)
	if len(texts) != 1 || texts[0] != "held for sign-in" {
		t.Fatalf("delivered %v", texts)
	}
	host.setReady(false)
	host.queueShare(host.generation, sharedDraft{Text: "pending before switch"})
	host.openRoute("/board")
	old := host.generation
	host.switchTarget("https://other.example")
	host.switchTarget("local")
	host.send = send
	host.queueShare(old, sharedDraft{Text: "finished reading after switch"})
	host.setReady(true)
	if len(texts) != 1 {
		t.Fatalf("delivered shares from before the switch: %v", texts)
	}
	if len(routes) != 0 {
		t.Fatalf("delivered routes from before the switch: %v", routes)
	}
}
