package main

import "github.com/nsgo-dev/nsgo/core"

const (
	appearanceKey = "dex.appearance"
	chatWidthKey  = "dex.chatWidth"
)

func appearanceKeyOf(value core.Appearance) string {
	for _, option := range appearances {
		if option.value == value {
			return option.key
		}
	}
	return "system"
}

func nativeChatWidth(cx *core.Scope) (*core.Signal[string], func(string)) {
	storage := cx.Storage()
	initial := "centered"
	if saved, ok := storage.GetItem(chatWidthKey); ok && saved == "wide" {
		initial = "wide"
	}
	state := core.NewSignal(cx, initial)
	return state, func(next string) {
		if next != "wide" {
			next = "centered"
		}
		_ = storage.SetItem(chatWidthKey, next)
		state.Set(next)
	}
}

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
