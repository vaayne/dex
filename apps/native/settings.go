package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
)

const appearanceKey = "dex.appearance"

type routeLabel struct {
	label func(*core.Scope) string
	route nativeRoute
}

var configurationPages = []routeLabel{
	{locales.General, workspaceWebRoute("/settings/general")},
	{locales.Providers, workspaceWebRoute("/settings/providers")},
	{locales.Runners, workspaceWebRoute("/settings/runners")},
	{locales.Secrets, workspaceWebRoute("/settings/secrets")},
	{locales.Plugins, workspaceWebRoute("/settings/plugins")},
	{locales.ArchivedBots, workspaceWebRoute("/settings/archived")},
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

func (s *workspaceShell) settings(cx *core.Scope) core.Node {
	workspace := ui.FormSection{Title: locales.Workspace(cx), Children: []core.Node{
		ui.FormRow{Title: locales.CurrentWorkspace(cx), Detail: s.workspaceLabel(cx, true)},
		ui.FormRow{Title: locales.SwitchWorkspace(cx), OnPress: s.switchWorkspace},
		ui.FormRow{Title: locales.ForgetWorkspace(cx), Variant: ui.FormRowDanger, OnPress: func() {
			cx.ShowAlert(core.AlertConfig{Title: locales.ForgetWorkspace(cx), Message: locales.ForgetWorkspaceConfirm(cx), Cancelable: true,
				Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}, {Label: locales.ForgetWorkspace(cx)}}}, func(index int) {
				if index == 1 {
					s.forgetWorkspace()
				}
			})
		}},
	}}
	appearance := ui.FormSection{Title: locales.Appearance(cx)}
	for _, option := range appearances {
		appearance.Children = append(appearance.Children, ui.FormRow{Title: option.label(cx), Value: func() string {
			if s.appearance.Get() == option.value {
				return locales.Selected(cx)
			}
			return ""
		}, OnPress: func() { s.setAppearance(option.value) }})
	}
	config := ui.FormSection{Title: locales.Configuration(cx)}
	for _, page := range configurationPages {
		config.Children = append(config.Children, ui.FormRow{Title: page.label(cx), OnPress: func() { s.open(page.route) }})
	}
	return core.Scroll{TestID: "settings-index", Style: ui.FillRest, Children: []core.Node{core.View{
		Style:    core.Style{Width: core.Pct(100), MaxWidth: core.Pt(660), AlignSelf: core.AlignCenter, Padding: core.All(20), Gap: 20},
		Children: []core.Node{workspace, appearance, config},
	}}}
}
