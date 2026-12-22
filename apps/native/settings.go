package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
)

const appearanceKey = "dex.appearance"

var appearances = []struct {
	key   string
	value core.Appearance
}{
	{"system", core.AppearanceSystem},
	{"light", core.AppearanceLight},
	{"dark", core.AppearanceDark},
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
func canCheckAppUpdates(cx *core.Scope) bool {
	m := updater.CapabilityOf(cx).Managed
	return m == updater.ManagedSelf || m == updater.ManagedPage
}
