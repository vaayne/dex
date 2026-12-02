package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/recally-io/dex/apps/native/locales"
)

func setupMacDesktop(cx *core.Scope, openSettings func()) {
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
			return []core.MenuItem{
				{Label: locales.TrayShow(cx), OnSelect: showWindow},
				{Label: locales.TraySwitchWorkspace(cx), OnSelect: func() {
					showWindow()
					openSettings()
				}},
				{Separator: true},
				{Label: locales.TrayQuit(cx), OnSelect: func() { desktop.RequestQuit(cx) }},
			}
		},
	})
	desktop.RegisterHotKey(cx, "ctrl+alt+meta+d", showWindow)
}
