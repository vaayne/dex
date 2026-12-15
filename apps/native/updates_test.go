package main

import (
	"encoding/json/v2"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/updater"
)

func nativeAppInfoEvents(t *testing.T, app *nsgotest.App) []nativeAppInfo {
	t.Helper()
	var out []nativeAppInfo
	for _, command := range app.FindMounted(workspaceView).NativeCommands {
		raw, ok := command.Args.(string)
		if !ok {
			continue
		}
		var payload struct {
			Name   string        `json:"name"`
			Detail nativeAppInfo `json:"detail"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			continue
		}
		if payload.Name == "dex-native-app-info" {
			out = append(out, payload.Detail)
		}
	}
	return out
}

func TestUserReceivesNativeAppInfoInEmbeddedPane(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless updater state and embedded host messages")
	}
	client := startNativeTestHTTP(t)

	for _, tc := range []struct {
		name        string
		state       core.UpdaterState
		wantManaged string
		wantStore   string
	}{
		{"self", core.UpdaterState{Managed: core.UpdaterSelf, AutomaticChecks: true}, "self", ""},
		{"page", core.UpdaterState{Managed: core.UpdaterPage}, "page", ""},
		{"development", core.UpdaterState{Managed: core.UpdaterDevelopment}, "development", ""},
		{"store", core.UpdaterState{Managed: core.UpdaterStore, Store: "App Store"}, "store", "App Store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rootScope *core.Scope
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				rootScope = cx
				return root(cx)
			},
				nsgotest.Size(1120, 760),
				nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}),
				nsgotest.Storage(map[string]string{savedOriginKey: client.origin}),
				nsgotest.UpdaterState(tc.state),
			)
			app.WaitFor(workspaceView, 15*time.Second)

			if got := nativeAppInfoEvents(t, app); len(got) != 0 {
				t.Fatalf("sent app info before ready: %+v", got)
			}

			embeddedReady(app)
			app.WaitUntil(10*time.Second, func() bool { return len(nativeAppInfoEvents(t, app)) == 1 })
			first := nativeAppInfoEvents(t, app)[0]
			if first.Managed != tc.wantManaged || first.Store != tc.wantStore || first.Phase != "idle" || first.Progress != nil {
				t.Fatalf("initial app info = %+v, want managed=%q store=%q phase=idle", first, tc.wantManaged, tc.wantStore)
			}

			// Reloading the WebView (unready -> ready) must resend the initial app info.
			app.Emit(workspaceView, "hostMessage", `{"op":"unready"}`)
			embeddedReady(app)
			app.WaitUntil(10*time.Second, func() bool { return len(nativeAppInfoEvents(t, app)) == 2 })

			if tc.state.Managed == core.UpdaterSelf {
				// Changing an unbridged updater field must not send a duplicate event.
				app.Post(func() { updater.SetAutomaticChecks(rootScope, false) })
				app.Settle()
				if got := nativeAppInfoEvents(t, app); len(got) != 2 {
					t.Fatalf("unchanged app info re-sent: count=%d, want 2", len(got))
				}

				// Discovering an update pushes the updated app info with available version and lastCheck.
				app.Update = func(bool) core.UpdateCheck {
					return core.UpdateCheck{Managed: core.UpdaterSelf, Version: "1.9.0"}
				}
				app.Emit(workspaceView, "hostMessage", `{"op":"checkAppUpdates"}`)
				app.WaitUntil(10*time.Second, func() bool {
					events := nativeAppInfoEvents(t, app)
					last := events[len(events)-1]
					return last.Available == "1.9.0" && last.LastCheck != 0
				})
				beforeRepeat := len(nativeAppInfoEvents(t, app))

				// Repeating the same check at the same timestamp must not re-send identical info.
				app.Emit(workspaceView, "hostMessage", `{"op":"checkAppUpdates"}`)
				app.Settle()
				if got := len(nativeAppInfoEvents(t, app)); got != beforeRepeat {
					t.Fatalf("identical update check re-sent app info: count=%d, want %d", got, beforeRepeat)
				}
			}
		})
	}
}

func TestUserChecksAppUpdatesFromEmbeddedPane(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless updater state and embedded host messages")
	}
	client := startNativeTestHTTP(t)

	for _, tc := range []struct {
		name      string
		managed   core.UpdaterManaged
		wantCheck bool
	}{
		{"self", core.UpdaterSelf, true},
		{"page", core.UpdaterPage, true},
		{"development", core.UpdaterDevelopment, false},
		{"store", core.UpdaterStore, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := nsgotest.Start(t, root,
				nsgotest.Size(1120, 760),
				nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}),
				nsgotest.Storage(map[string]string{savedOriginKey: client.origin}),
				nsgotest.UpdaterState(core.UpdaterState{Managed: tc.managed}),
			)
			app.WaitFor(workspaceView, 15*time.Second)

			// Requests before ready are ignored.
			app.Emit(workspaceView, "hostMessage", `{"op":"checkAppUpdates"}`)
			if len(app.UpdateChecks) != 0 {
				t.Fatalf("check before ready triggered updater: %v", app.UpdateChecks)
			}

			embeddedReady(app)
			app.Emit(workspaceView, "hostMessage", `{"op":"checkAppUpdates"}`)
			if tc.wantCheck {
				if !slices.Equal(app.UpdateChecks, []bool{false}) {
					t.Fatalf("managed %v: update checks = %v, want [false]", tc.managed, app.UpdateChecks)
				}
			} else if len(app.UpdateChecks) != 0 {
				t.Fatalf("managed %v: update checks = %v, want none", tc.managed, app.UpdateChecks)
			}
		})
	}
}

func TestUserChecksAppUpdatesFromNativeSearch(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless multi-platform search environments")
	}

	platforms := []struct {
		name   string
		env    core.Environment
		width  core.Points
		height core.Points
		mobile bool
	}{
		{"macOS", core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}, 1120, 760, false},
		{"iOS", core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, ReduceMotion: true}, 393, 852, true},
		{"Android", core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, ReduceMotion: true}, 393, 852, true},
	}
	managedCases := []struct {
		name      string
		managed   core.UpdaterManaged
		wantShown bool
	}{
		{"self", core.UpdaterSelf, true},
		{"page", core.UpdaterPage, true},
		{"development", core.UpdaterDevelopment, false},
		{"store", core.UpdaterStore, false},
	}

	client := startNativeTestHTTP(t)
	const label = "Check for App Updates…"
	for _, platform := range platforms {
		for _, mc := range managedCases {
			t.Run(platform.name+"/"+mc.name, func(t *testing.T) {
				origin := localWorkspaceTarget
				if !platform.mobile {
					origin = client.origin
				}
				app := nsgotest.Start(t, root,
					nsgotest.Size(platform.width, platform.height),
					nsgotest.Environment(platform.env),
					nsgotest.Storage(map[string]string{savedOriginKey: origin}),
					nsgotest.UpdaterState(core.UpdaterState{Managed: mc.managed}),
				)
				app.WaitFor("id:workspace-shell", 15*time.Second)

				if platform.mobile {
					app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
					app.WaitFor("id:drawer-search", 10*time.Second)
					app.Press("id:drawer-search")
				} else {
					app.Key("mod+k")
				}
				app.WaitFor("id:command-search", 10*time.Second)
				app.Type("id:command-search", "Check for App Updates")

				option := "id:command-search >> role:option " + label
				if !mc.wantShown {
					if app.Exists(option) {
						t.Fatalf("%s/%s: search showed %q unexpectedly", platform.name, mc.name, label)
					}
					return
				}
				app.WaitFor(option, 10*time.Second)
				app.Submit("id:command-search")
				app.WaitForGone("id:command-search", 10*time.Second)
				if !slices.Equal(app.UpdateChecks, []bool{false}) {
					t.Fatalf("%s/%s: update checks = %v, want [false]", platform.name, mc.name, app.UpdateChecks)
				}
			})
		}
	}
}
