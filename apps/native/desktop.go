//go:build !js

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/vaayne/dex/apps/assets"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/artifact"
)

const macTitleBarHeight = 52

type macDesktopState struct {
	launchAtLogin    *core.Signal[bool]
	showHotKey       *desktop.HotKey
	quickAskHotKey   *desktop.HotKey
	setLaunchAtLogin func(bool)
}

func setupMacDesktop(cx *core.Scope, commandsReady func() bool, command func(string), openSettings, toggleQuickAsk func()) *macDesktopState {
	w := cx.CurrentWindow()
	if w == nil {
		return nil
	}
	rememberMacWindowFrame(cx, w)
	w.OnClosing(cx, func(c *core.WindowClosing) {
		c.Cancel()
		w.Hide()
	})
	desktop.SetTitleBar(cx, core.TitleBarHidden, macTitleBarHeight)
	desktop.SetWindowMaterial(cx, core.WindowMaterialSidebar)
	launchAtLogin := core.NewSignal(cx, false)
	refreshLaunchAtLogin := func() {
		desktop.LaunchAtLogin(cx, func(on bool) { launchAtLogin.Set(on) })
	}
	refreshLaunchAtLogin()
	setLaunchAtLogin := func(on bool) {
		desktop.SetLaunchAtLogin(cx, on)
		refreshLaunchAtLogin()
	}
	showWindow := w.Focus
	switchWorkspace := func() { showWindow(); openSettings() }
	checkUpdates := func() { updater.Check(cx) }
	quit := func() { desktop.RequestQuit(cx) }
	cx.Effect(func() {
		ready := commandsReady()
		item := func(label, shortcut, name string) core.MenuItem {
			if !ready {
				return core.MenuItem{Label: label, Disabled: true}
			}
			return core.MenuItem{Label: label, Shortcut: shortcut, OnSelect: func() { showWindow(); command(name) }}
		}
		dockItem := func(label, name string) core.MenuItem {
			if !ready {
				return core.MenuItem{Label: label, Disabled: true}
			}
			return core.MenuItem{Label: label, OnSelect: func() { showWindow(); command(name) }}
		}
		separator := core.MenuItem{Separator: true}
		dex := []core.MenuItem{{Label: locales.MenuAbout(cx), Role: core.MenuAbout}, separator}
		if canCheckAppUpdates(cx) {
			dex = append(dex, core.MenuItem{Label: locales.TrayCheckUpdates(cx), OnSelect: checkUpdates})
		}
		dex = append(dex,
			item(locales.MenuSettings(cx), "mod+,", "settings"),
			core.MenuItem{Label: locales.MenuSwitchWorkspace(cx), OnSelect: switchWorkspace},
			separator,
			core.MenuItem{Role: core.MenuServices},
			separator,
			core.MenuItem{Label: locales.MenuHide(cx), Role: core.MenuHide},
			core.MenuItem{Role: core.MenuHideOthers},
			core.MenuItem{Role: core.MenuShowAll},
			separator,
			core.MenuItem{Label: locales.TrayQuit(cx), Role: core.MenuQuit, OnSelect: quit},
		)
		desktop.SetApplicationMenu(cx, []core.MenuItem{
			{Label: "Dex", Items: dex},
			{Label: locales.MenuFile(cx), Items: []core.MenuItem{
				item(locales.MenuNewSession(cx), "mod+n", "new-session"),
				{Label: locales.QuickAskMenu(cx), OnSelect: toggleQuickAsk},
				item(locales.MenuOpenBoard(cx), "mod+shift+b", "board"),
				separator,
				{Label: locales.MenuClose(cx), Role: core.MenuClose},
			}},
			{Label: locales.MenuEdit(cx), Items: []core.MenuItem{
				{Role: core.MenuUndo}, {Role: core.MenuRedo}, separator,
				{Role: core.MenuCut}, {Role: core.MenuCopy}, {Role: core.MenuPaste},
				{Role: core.MenuPasteAndMatchStyle}, {Role: core.MenuDelete}, {Role: core.MenuSelectAll},
			}},
			{Label: locales.MenuView(cx), Items: []core.MenuItem{
				item(locales.MenuSearch(cx), "mod+k", "search"),
				item(locales.MenuToggleSidebar(cx), "mod+b", "toggle-sidebar"),
				item(locales.MenuToggleSessions(cx), "mod+alt+b", "toggle-session-rail"),
				item(locales.MenuSessions(cx), "mod+j", "switcher"),
				separator,
				{Role: core.MenuToggleFullScreen},
			}},
			{Role: core.MenuWindowMenu, Items: []core.MenuItem{
				{Role: core.MenuMinimize}, {Role: core.MenuZoom}, separator, {Role: core.MenuBringAllToFront},
			}},
		})
		desktop.SetDockMenu(cx, []core.MenuItem{
			dockItem(locales.MenuNewSession(cx), "new-session"),
			{Label: locales.QuickAskMenu(cx), OnSelect: toggleQuickAsk},
			dockItem(locales.MenuOpenBoard(cx), "board"),
			separator,
			{Label: locales.MenuSwitchWorkspace(cx), OnSelect: switchWorkspace},
		})
	})
	showHotKey := desktop.RegisterHotKey(cx, "ctrl+alt+meta+d", showWindow)
	quickAskHotKey := desktop.RegisterHotKey(cx, "ctrl+alt+meta+space", toggleQuickAsk)
	const trayName = "Dex"
	desktop.NewTray(cx, desktop.TrayOptions{
		Icon:     assets.DexTrayPNG,
		Template: true,
		Tooltip:  trayName,
		OnClick:  showWindow,
		Menu: func() []core.MenuItem {
			items := []core.MenuItem{
				{Label: trayHotKeyLabel(cx, locales.TrayShow(cx), "⌃⌥⌘D", showHotKey.State()), OnSelect: showWindow},
				{Label: trayHotKeyLabel(cx, locales.QuickAskMenu(cx), "⌃⌥⌘Space", quickAskHotKey.State()), OnSelect: toggleQuickAsk},
				{Label: locales.TraySwitchWorkspace(cx), OnSelect: switchWorkspace},
			}
			if canCheckAppUpdates(cx) {
				items = append(items, core.MenuItem{Label: locales.TrayCheckUpdates(cx), OnSelect: checkUpdates})
			}
			return append(items, core.MenuItem{Separator: true}, core.MenuItem{
				Label: locales.TrayQuit(cx), OnSelect: quit,
			})
		},
	})
	nameMacTray(cx, trayName)
	return &macDesktopState{
		launchAtLogin:    launchAtLogin,
		showHotKey:       showHotKey,
		quickAskHotKey:   quickAskHotKey,
		setLaunchAtLogin: setLaunchAtLogin,
	}
}

func trayHotKeyLabel(cx *core.Scope, label, key string, state desktop.HotKeyState) string {
	switch state {
	case desktop.HotKeyTaken:
		return locales.TrayHotKeyTaken(cx, label, key)
	case desktop.HotKeyUnsupported:
		return locales.TrayHotKeyUnsupported(cx, label, key)
	case desktop.HotKeyPending, desktop.HotKeyRegistered:
	}
	return label
}

func openDesktopArtifact(cx *core.Scope, target string, local *localWorkspace, msg hostMessage) {
	if target != localWorkspaceTarget || cx.Env().OS() != core.OSMacOS {
		return
	}
	if msg.Op == "quickLookArtifact" && !desktop.CanQuickLook(cx) {
		return
	}
	local.mu.Lock()
	dir := local.dataDir
	local.mu.Unlock()
	if dir == "" {
		return
	}
	path, err := artifact.ResolveLocalFile(dir, msg.ArtifactID, msg.Version)
	if err != nil {
		return
	}
	switch msg.Op {
	case "revealArtifact":
		desktop.RevealFile(cx, path, nil)
	case "quickLookArtifact":
		desktop.QuickLook(cx, []string{path}, 0)
	}
}
