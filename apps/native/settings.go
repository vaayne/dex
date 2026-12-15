package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/apps/native/locales"
)

const appearanceKey = "dex.appearance"

const (
	chatWidthKey      = "dex.chat.width"
	chatWidthCentered = "centered"
	chatWidthWide     = "wide"
)

type routeLabel struct {
	label func(*core.Scope) string
	route nativeRoute
}

var configurationPages = []routeLabel{
	{locales.General, workspaceWebRoute("/settings/general")},
	{locales.Providers, workspaceWebRoute("/settings/providers")},
	{locales.Runners, workspaceWebRoute("/settings/runners")},
	{locales.Secrets, workspaceWebRoute("/settings/secrets")},
	{locales.About, workspaceWebRoute("/settings/about")},
}

var appearances = []struct {
	key   string
	value core.Appearance
	label func(*core.Scope) string
}{
	{"system", core.AppearanceSystem, locales.AppearanceSystem},
	{"light", core.AppearanceLight, locales.AppearanceLight},
	{"dark", core.AppearanceDark, locales.AppearanceDark},
}

func nativeAppearance(cx *core.Scope) (*core.Signal[core.Appearance], func(core.Appearance)) {
	storage := cx.Storage()
	saved, _ := storage.GetItem(appearanceKey)
	initial := core.AppearanceSystem
	for _, option := range appearances {
		if saved == option.key {
			initial = option.value
			break
		}
	}
	state := core.NewSignal(cx, initial)
	cx.SetAppearance(initial)
	return state, func(next core.Appearance) {
		for _, option := range appearances {
			if option.value == next {
				_ = storage.SetItem(appearanceKey, option.key)
				state.Set(next)
				cx.SetAppearance(next)
				return
			}
		}
	}
}
func nativeChatWidth(cx *core.Scope) (*core.Signal[string], func(string)) {
	storage := cx.Storage()
	saved, _ := storage.GetItem(chatWidthKey)
	initial := chatWidthCentered
	if saved == chatWidthWide {
		initial = chatWidthWide
	}
	state := core.NewSignal(cx, initial)
	return state, func(next string) {
		if next != chatWidthCentered && next != chatWidthWide {
			return
		}
		_ = storage.SetItem(chatWidthKey, next)
		state.Set(next)
	}
}

func canCheckAppUpdates(cx *core.Scope) bool {
	m := updater.CapabilityOf(cx).Managed
	return m == updater.ManagedSelf || m == updater.ManagedPage
}
