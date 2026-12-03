package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUserSeesMobileTabsOnlyInACompatibleWorkspaceWithoutOverlays(t *testing.T) {
	t.Parallel()
	const tabs = "id:workspace-tabs"
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}
	var receive func(string)
	var setPhase func(connectionPhase)
	var switchTarget func(string)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		phase := core.NewSignal(cx, editAddress)
		host := workspaceHost{target: "first", mobile: core.NewSignal(cx, mobileNavigation{})}
		var notices nativeNotifications
		setPhase = phase.Set
		switchTarget = host.switchTarget
		receive = func(raw string) { host.receive(cx, nil, &notices, raw) }
		return core.Show{
			When: func() bool { return host.showTabBar(phase.Get(), cx.Env().KeyboardHeight()) },
			Then: func(view *core.Scope) core.Node {
				bar := host.mobileTabBar(view)
				bar.Style.Height = core.Pt(64) // The headless driver has no intrinsic tab bar height.
				return bar
			},
		}
	}, nsgotest.Environment(env))
	post := func(raw string) {
		app.Post(func() { receive(raw) })
		app.Settle()
	}
	assertHidden := func(reason string) {
		t.Helper()
		if app.Exists(tabs) {
			t.Fatalf("tabs visible %s", reason)
		}
	}
	assertHidden("on the connection screen")
	app.Post(func() { setPhase(online) })
	post(`{"op":"ready"}`)
	assertHidden("for an older server")
	post(`{"op":"ready","mobileTabs":true}`)
	assertHidden("before the first route update")
	for _, test := range []struct {
		message string
		want    float64
	}{
		{`{"op":"mobileNav","tab":"bots"}`, 0},
		{`{"op":"mobileNav","tab":"board"}`, 1},
		{`{"op":"mobileNav","tab":"integrations"}`, 2},
		{`{"op":"mobileNav","tab":"settings"}`, 3},
		{`{"op":"mobileNav","tab":"none","canGoBack":true}`, 4},
		{`{"op":"mobileNav","tab":"invalid"}`, 4},
	} {
		post(test.message)
		if got := app.Find(tabs).NativeProps["selectedIndex"]; got != test.want {
			t.Errorf("selection after %s = %v, want %v", test.message, got, test.want)
		}
	}
	for _, test := range []struct{ message, badge string }{
		{`{"op":"badge","count":1}`, "1"},
		{`{"op":"badge","count":99}`, "99"},
		{`{"op":"badge","count":100}`, "99+"},
		{`{"op":"badge","count":0}`, ""},
		{`{"op":"badge","count":-1}`, ""},
		{`{"op":"badge","count":4}`, "4"},
	} {
		post(test.message)
		bar := app.Find(tabs)
		if bar.TabBadge(0).Text != "" || bar.TabBadge(1).Text != test.badge || bar.TabBadge(2).Text != "" || bar.TabBadge(3).Text != "" {
			t.Errorf("tab badges after %s = %v, %v, %v, %v; want only Board %q", test.message, bar.TabBadge(0), bar.TabBadge(1), bar.TabBadge(2), bar.TabBadge(3), test.badge)
		}
	}
	post(`{"op":"mobileNav","tab":"board","hideTabBar":true,"canGoBack":true}`)
	assertHidden("in a Board detail page")
	post(`{"op":"mobileNav","tab":"bots","hideTabBar":true,"canGoBack":true}`)
	assertHidden("while an overlay is open")
	env.KeyboardHeight = 240
	app.SetEnvironment(env)
	post(`{"op":"mobileNav","tab":"board"}`)
	assertHidden("while the keyboard is open")
	env.KeyboardHeight = 0
	app.SetEnvironment(env)
	app.Find(tabs)

	app.Post(func() { setPhase(switchWorkspace) })
	app.Settle()
	assertHidden("in the workspace switcher")
	app.Post(func() { setPhase(online) })
	post(`{"op":"unready"}`)
	assertHidden("after the Shell becomes unready")
	post(`{"op":"mobileNav","tab":"settings","hideTabBar":true,"canGoBack":true}`)
	post(`{"op":"ready","mobileTabs":true}`)
	post(`{"op":"mobileNav","tab":"bots"}`)
	if bar := app.Find(tabs); bar.TabBadge(1).Text != "4" || bar.NativeProps["selectedIndex"] != float64(0) {
		t.Fatalf("reloaded shell did not preserve the badge and reset the selection: %v", bar.NativeProps)
	}
	app.Post(func() { switchTarget("second") })
	app.Settle()
	assertHidden("after a workspace change")
	post(`{"op":"ready","mobileTabs":true}`)
	post(`{"op":"mobileNav","tab":"bots"}`)
	if badge := app.Find(tabs).TabBadge(1); badge.Text != "" {
		t.Fatalf("badge from the previous workspace: %v", badge)
	}
}

func TestUserUsesAndroidBackForTheSwitcherBeforeWebNavigation(t *testing.T) {
	t.Parallel()
	var receive func(string)
	var openSwitcher func()
	var restored, webBack int
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		phase := core.NewSignal(cx, online)
		openSwitcher = func() { phase.Set(switchWorkspace) }
		host := workspaceHost{mobile: core.NewSignal(cx, mobileNavigation{}), send: func(name string, detail any) {
			if name == "dex-native-back" && detail == true {
				webBack++
			}
		}}
		var notices nativeNotifications
		receive = func(raw string) { host.receive(cx, nil, &notices, raw) }
		cx.OnBackPress(func() bool {
			return host.mobileBack(phase.Get(), func() {
				phase.Set(online)
				restored++
			})
		})
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))

	app.Back()
	app.Post(func() {
		receive(`{"op":"ready","mobileTabs":true}`)
		receive(`{"op":"mobileNav","tab":"settings","canGoBack":true}`)
		openSwitcher()
	})
	app.Settle()
	app.Back()
	if restored != 1 || webBack != 0 || app.BackUnhandled != 1 {
		t.Fatalf("after switcher Back: restored=%d web=%d unhandled=%d", restored, webBack, app.BackUnhandled)
	}
	app.Back()
	app.Post(func() { receive(`{"op":"mobileNav","tab":"bots"}`) })
	app.Settle()
	app.Back()
	if restored != 1 || webBack != 1 || app.BackUnhandled != 2 {
		t.Fatalf("after Web and system Back: restored=%d web=%d unhandled=%d", restored, webBack, app.BackUnhandled)
	}
}

func TestUserReceivesOnlyFilesWithinShareBudget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := func(name string, size int64) mobile.SharedItem {
		t.Helper()
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		return mobile.SharedItem{Path: path, Name: name, MIME: "application/pdf"}
	}

	first := file("first.pdf", 6<<20)
	second := file("second.pdf", 4<<20)
	over := file("too-large.pdf", 1)
	batch := readSharedDraft([]mobile.SharedItem{{Text: "https://example.com"}, first, second, over})
	if len(batch.Files) != 2 || len(batch.Files[0].Data)+len(batch.Files[1].Data) != 10<<20 ||
		!strings.Contains(batch.Text, "https://example.com") || !strings.Contains(batch.Text, "too-large.pdf") {
		t.Fatalf("unexpected share: %d files, text %q", len(batch.Files), batch.Text)
	}

	items := make([]mobile.SharedItem, 10, 11)
	for i := range items {
		items[i] = over
	}
	batch = readSharedDraft(append(items, file("eleventh.pdf", 1)))
	if len(batch.Files) != 10 || !strings.Contains(batch.Text, "eleventh.pdf") {
		t.Fatalf("unexpected share: %d files, text %q", len(batch.Files), batch.Text)
	}
}
