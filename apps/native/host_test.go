package main

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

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
