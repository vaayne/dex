package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/artifact"
)

func setupMacDesktop(cx *core.Scope, openSettings, toggleQuickAsk func()) {
	w := cx.CurrentWindow()
	if w == nil {
		return
	}
	w.OnClosing(cx, func(c *core.WindowClosing) {
		c.Cancel()
		w.Hide()
	})
	showWindow := w.Focus
	desktop.NewTray(cx, desktop.TrayOptions{
		Title:   "Dex",
		Tooltip: "Dex",
		OnClick: showWindow,
		Menu: func() []core.MenuItem {
			items := []core.MenuItem{
				{Label: locales.TrayShow(cx), OnSelect: showWindow},
				{Label: locales.QuickAskMenu(cx), OnSelect: toggleQuickAsk},
				{Label: locales.TraySwitchWorkspace(cx), OnSelect: func() {
					showWindow()
					openSettings()
				}},
			}
			if updater.CapabilityOf(cx).Managed == updater.ManagedSelf {
				items = append(items, core.MenuItem{Label: locales.TrayCheckUpdates(cx), OnSelect: func() { updater.Check(cx) }})
			}
			return append(items, core.MenuItem{Separator: true}, core.MenuItem{
				Label: locales.TrayQuit(cx), OnSelect: func() { desktop.RequestQuit(cx) },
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
