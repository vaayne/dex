package main

import (
	"encoding/json/v2"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUserGetsCurrentContextOnlyFromReadyWorkspace(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("This test supplies system events to the headless host.")
	}
	for _, platform := range []core.OS{core.OSMacOS, core.OSIOS, core.OSAndroid} {
		t.Run(string(platform), func(t *testing.T) {
			t.Setenv("DEX_DATA_DIR", t.TempDir())
			env := core.Environment{OS: platform, Idiom: core.IdiomPhone, SafeArea: core.Edges{Top: 47, Bottom: 34, Left: 11.5}}
			if platform == core.OSMacOS {
				env.Idiom = core.IdiomDesktop
			}
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				if err := cx.Storage().SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
					t.Fatal(err)
				}
				return root(cx)
			}, nsgotest.Environment(env))
			const web = "id:dex-workspace"
			if platform == core.OSMacOS {
				app.WaitFor("id:desktop-shell", 15*time.Second)
				app.Press("text:Integrations")
			} else {
				app.WaitFor("id:mobile-shell", 15*time.Second)
				app.SelectTab("id:tab-bar", 2)
			}
			app.WaitFor(web, 15*time.Second)
			contextEvents := func() []string {
				var events []string
				for _, command := range app.Find(web).NativeCommands {
					var event struct {
						Name   string `json:"name"`
						Detail any    `json:"detail"`
					}
					if raw, ok := command.Args.(string); ok && json.Unmarshal([]byte(raw), &event) == nil &&
						(event.Name == "dex-native-window-focus" || event.Name == "dex-native-geometry") {
						detail, err := json.Marshal(event.Detail, json.Deterministic(true))
						if err != nil {
							t.Fatal(err)
						}
						events = append(events, event.Name+" "+string(detail))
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
			ready := func() { app.Emit(web, "hostMessage", `{"op":"ready","embedded":true}`) }

			// Given a page that has not announced readiness, keep system events native.
			focus(true)
			assertEvents()
			ready()
			var want []string
			if platform == core.OSMacOS {
				want = append(want, "dex-native-window-focus true")
				assertEvents(want...)
				focus(false)
				focus(nil)
				want = append(want, "dex-native-window-focus false", "dex-native-window-focus null")
			} else {
				want = append(want, `dex-native-geometry {"bottom":34,"keyboard":0,"left":11.5,"right":0,"top":47}`)
				assertEvents(want...)
				env.KeyboardHeight = 291
				app.SetEnvironment(env)
				want = append(want, `dex-native-geometry {"bottom":34,"keyboard":291,"left":11.5,"right":0,"top":47}`)
			}
			assertEvents(want...)

			// A navigation resets readiness; the next ready page gets the current snapshot.
			app.Emit(web, "hostReset", nil)
			focus(true)
			env.KeyboardHeight = 0
			app.SetEnvironment(env)
			assertEvents(want...)
			ready()
			assertEvents(append(want, want[0])...)
		})
	}
}

func TestUserCompletesMcpOAuthInTheSystemBrowser(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test supplies browser responses to the headless host.")
	}
	var receive func(string, string)
	var capability any
	type result struct{ Nonce, Status, Error string }
	var results []result
	browser := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{target: "https://dex.example", send: func(name string, detail any) {
			switch name {
			case "dex-native-oauth":
				capability = detail
			case "dex-native-oauth-result":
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
		var notices nativeNotifications
		receive = func(target, nonce string) {
			raw, err := json.Marshal(map[string]string{"op": "mcpOAuth", "url": target, "nonce": nonce})
			if err != nil {
				t.Error(err)
				return
			}
			host.receive(cx, nil, &notices, string(raw))
		}
		host.receive(cx, nil, &notices, `{"op":"ready"}`)
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	if capability != true {
		t.Fatalf("OAuth capability on ready = %v, want true", capability)
	}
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
	var texts []string
	host := workspaceHost{target: "local", send: func(name string, detail any) {
		if name != "dex-native-share" {
			t.Fatalf("unexpected event %q", name)
		}
		texts = append(texts, detail.(sharedDraft).Text)
	}}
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
	old := host.generation
	host.switchTarget("https://other.example")
	host.switchTarget("local")
	host.queueShare(old, sharedDraft{Text: "finished reading after switch"})
	host.setReady(true)
	if len(texts) != 1 {
		t.Fatalf("delivered shares from before the switch: %v", texts)
	}
}

func TestUserGetsMobileHostEventsOnlyInAReadyMobileShell(t *testing.T) {
	t.Parallel()
	for _, platform := range []core.OS{core.OSIOS, core.OSAndroid, core.OSMacOS} {
		t.Run(string(platform), func(t *testing.T) {
			t.Parallel()
			var events []string
			var receive func(string)
			var choose func(int)
			var reset func()
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				host := workspaceHost{onAppearance: cx.SetAppearance, send: func(name string, detail any) {
					switch name {
					case "dex-native-mobile-tabs":
						if detail == true {
							events = append(events, name)
						}
					case "dex-native-tab":
						events = append(events, detail.(string))
					}
				}}
				var notices nativeNotifications
				if platform != core.OSMacOS {
					host.mobile = core.NewSignal(cx, mobileNavigation{})
					choose = host.mobileTabBar(cx).OnChange
				} else {
					choose = func(int) {}
				}
				receive = func(raw string) { host.receive(cx, nil, &notices, raw) }
				reset = host.reset
				return core.View{}
			}, nsgotest.Environment(core.Environment{OS: platform, Idiom: core.IdiomPhone}))

			app.Post(func() {
				receive(`{"op":"mobileNav","tab":"board","hideTabBar":true,"canGoBack":true}`)
				receive(`{"op":"ready"}`)
				choose(0)
				receive(`{"op":"ready","mobileTabs":true}`)
				choose(0)
				receive(`{"op":"mobileNav","tab":"bots","hideTabBar":false}`)
				choose(0)
				choose(1)
				choose(2)
				choose(3)
				choose(4)
				receive(`{"op":"mobileNav","tab":"none","hideTabBar":true,"canGoBack":true}`)
				choose(0)
				receive(`{"op":"unready"}`)
				choose(0)
				receive(`{"op":"appearance","value":"dark"}`)
			})
			app.Settle()
			var want []string
			if platform != core.OSMacOS {
				want = []string{"dex-native-mobile-tabs", "bots", "board", "integrations", "settings"}
			}
			if !slices.Equal(events, want) || app.Appearance != core.AppearanceSystem {
				t.Fatalf("events = %v, want %v; unready appearance = %v", events, want, app.Appearance)
			}

			app.Post(func() { receive(`{"op":"ready","mobileTabs":true}`) })
			for _, test := range []struct {
				value string
				want  core.Appearance
			}{
				{"light", core.AppearanceLight},
				{"dark", core.AppearanceDark},
				{"system", core.AppearanceSystem},
				{"dark", core.AppearanceDark},
			} {
				app.Post(func() { receive(`{"op":"appearance","value":"` + test.value + `"}`) })
				app.Settle()
				if app.Appearance != test.want {
					t.Fatalf("appearance after %q = %v, want %v", test.value, app.Appearance, test.want)
				}
			}
			app.Post(reset)
			app.Settle()
			if app.Appearance != core.AppearanceSystem {
				t.Fatalf("appearance after reset = %v, want system", app.Appearance)
			}
		})
	}
}
