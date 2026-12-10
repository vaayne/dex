package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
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

type settingsPageSpec struct {
	label   func(*core.Scope) string
	summary func(*core.Scope) string
	icon    func() *core.SVG
	route   nativeRoute
}

var settingsPageSpecs = []settingsPageSpec{
	{locales.General, locales.GeneralSummary, lucide.SlidersHorizontal, workspaceWebRoute("/settings/general")},
	{locales.Providers, locales.ProvidersSummary, lucide.Plug, workspaceWebRoute("/settings/providers")},
	{locales.Runners, locales.RunnersSummary, lucide.Server, workspaceWebRoute("/settings/runners")},
	{locales.Secrets, locales.SecretsSummary, lucide.KeyRound, workspaceWebRoute("/settings/secrets")},
	{locales.About, locales.AboutSummary, lucide.Info, workspaceWebRoute("/settings/about")},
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

func (s *workspaceShell) settings(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	wsIcon := lucide.Globe
	if s.client.local != nil {
		wsIcon = lucide.Laptop
	}
	workspace := ui.FormSection{Title: locales.Workspace(cx), Children: []core.Node{
		ui.FormRow{Leading: ui.Icon(wsIcon, 18, colors.Muted), LeadingWidth: 22, Title: s.workspaceLabel(cx, true), Value: func() string { return locales.SwitchWorkspace(cx) }, Label: locales.SwitchWorkspace(cx), OnPress: s.switchWorkspace},
		ui.FormRow{Title: locales.ForgetWorkspace(cx), Variant: ui.FormRowDanger, OnPress: func() {
			cx.ShowAlert(core.AlertConfig{Title: locales.ForgetWorkspace(cx), Message: locales.ForgetWorkspaceConfirm(cx), Cancelable: true,
				Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}, {Label: locales.ForgetWorkspace(cx)}}}, func(index int) {
				if index == 1 {
					s.forgetWorkspace()
				}
			})
		}},
	}}
	appearanceOptions := make([]ui.Option[core.Appearance], 0, len(appearances))
	for _, option := range appearances {
		appearanceOptions = append(appearanceOptions, ui.Option[core.Appearance]{Value: option.value, Label: option.label(cx)})
	}
	appearance := core.View{
		Style: core.Style{Gap: 8},
		Children: []core.Node{
			core.Text{Content: locales.Appearance(cx), Style: ui.TypeCaption.Merge(core.Style{Padding: core.Symmetric(0, 4)}), StyleFunc: ui.Colored(ui.ColorsOf(cx).Muted)},
			ui.Tabs[core.Appearance]{
				TestID:   "settings-appearance",
				Variant:  ui.TabsSegmented,
				Equal:    true,
				Label:    locales.Appearance(cx),
				Options:  appearanceOptions,
				Value:    s.appearance.Get,
				OnChange: s.setAppearance,
			},
		},
	}
	pages := ui.FormSection{}
	for _, page := range settingsPageSpecs {
		pages.Children = append(pages.Children, ui.FormRow{
			Leading:      ui.Icon(page.icon, 18, colors.Muted),
			LeadingWidth: 22,
			Title:        page.label(cx),
			Detail:       page.summary(cx),
			OnPress:      func() { s.open(page.route) },
		})
	}
	return core.Scroll{TestID: "settings-index", Style: ui.FillRest, Children: []core.Node{core.View{
		Style:    core.Style{Width: core.Pct(100), MaxWidth: core.Pt(660), AlignSelf: core.AlignCenter, Padding: core.All(16), Gap: 20},
		Children: []core.Node{workspace, appearance, pages},
	}}}
}
