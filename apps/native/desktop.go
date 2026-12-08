package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/artifact"
)

const macTitleBarHeight = 48

type macTitleBarState struct {
	Left     float64 `json:"left"`
	Merged   bool    `json:"merged"`
	Material bool    `json:"material"`
}

func setupMacDesktop(cx *core.Scope, mergedChrome, commandsReady func() bool, command func(string), openSettings, toggleQuickAsk func()) {
	w := cx.CurrentWindow()
	if w == nil {
		return
	}
	w.OnClosing(cx, func(c *core.WindowClosing) {
		c.Cancel()
		w.Hide()
	})
	desktop.SetWindowMaterial(cx, core.WindowMaterialSidebar)
	cx.Effect(func() {
		if mergedChrome() {
			desktop.SetTitleBar(cx, core.TitleBarHidden, macTitleBarHeight)
		} else {
			desktop.SetTitleBar(cx, desktop.TitleBarSystem, 0)
		}
	})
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
		separator := core.MenuItem{Separator: true}
		dex := []core.MenuItem{{Label: locales.MenuAbout(cx), Role: core.MenuAbout}, separator}
		if updater.CapabilityOf(cx).Managed == updater.ManagedSelf {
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
				item(locales.MenuToggleSidebar(cx), `mod+\`, "toggleSidebar"),
				separator,
				{Role: core.MenuToggleFullScreen},
			}},
			{Role: core.MenuWindowMenu, Items: []core.MenuItem{
				{Role: core.MenuMinimize}, {Role: core.MenuZoom}, separator, {Role: core.MenuBringAllToFront},
			}},
		})
	})
	desktop.NewTray(cx, desktop.TrayOptions{
		Title:   "Dex",
		Tooltip: "Dex",
		OnClick: showWindow,
		Menu: func() []core.MenuItem {
			items := []core.MenuItem{
				{Label: locales.TrayShow(cx), OnSelect: showWindow},
				{Label: locales.QuickAskMenu(cx), OnSelect: toggleQuickAsk},
				{Label: locales.TraySwitchWorkspace(cx), OnSelect: switchWorkspace},
			}
			if updater.CapabilityOf(cx).Managed == updater.ManagedSelf {
				items = append(items, core.MenuItem{Label: locales.TrayCheckUpdates(cx), OnSelect: checkUpdates})
			}
			return append(items, core.MenuItem{Separator: true}, core.MenuItem{
				Label: locales.TrayQuit(cx), OnSelect: quit,
			})
		},
	})
	desktop.RegisterHotKey(cx, "ctrl+alt+meta+d", showWindow)
	desktop.RegisterHotKey(cx, "ctrl+alt+meta+space", toggleQuickAsk)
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
	path, err := artifact.ResolveLocalFile(dir, msg.BotID, msg.Name)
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
