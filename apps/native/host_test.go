package main

import (
	"encoding/json/v2"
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
			ready := func() { app.Emit(web, "hostMessage", `{"op":"ready","chrome":true}`) }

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
