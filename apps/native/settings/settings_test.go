//go:build !js

package settings

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/internal/apitypes"
)

func TestSettingsIndexAndGeneralPages(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless settings contract")
	}

	var openedPath string
	var switched bool
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return IndexPage(cx, Props{
			Appearance:        func() core.Appearance { return core.AppearanceDark },
			OnSetAppearance:   func(core.Appearance) {},
			ChatWidth:         func() string { return "centered" },
			OnSetWidth:        func(string) {},
			OnOpenPath:        func(p string) { openedPath = p },
			OnSwitchWorkspace: func() { switched = true },
			ProviderErrors:    func() int { return 2 },
		})
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}))

	app.WaitFor("id:settings-index-page", 5*time.Second)
	app.WaitFor("id:settings-provider-error-dot", 5*time.Second)
	app.Press("id:settings-index-general")
	if openedPath != "/settings/general" {
		t.Fatalf("openedPath = %q, want /settings/general", openedPath)
	}
	app.Press("id:settings-switch-workspace")
	if !switched {
		t.Fatal("expected Switch Workspace press to fire OnSwitchWorkspace")
	}
}

func TestSettingsGeneralAppearanceWidthAndBotDefaults(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless general settings contract")
	}

	var gotAppearance core.Appearance
	var gotWidth string
	var gotTab string
	var savedCtx *int64
	botID := "default"
	defBot := &apitypes.Bot{
		Id:       &botID,
		Name:     "Dex",
		Provider: "openai",
		ModelId:  "gpt-5",
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		appearance := core.NewSignal(cx, core.AppearanceSystem)
		width := core.NewSignal(cx, "centered")
		return GeneralPage(cx, Props{
			Appearance: appearance.Get,
			OnSetAppearance: func(a core.Appearance) {
				gotAppearance = a
				appearance.Set(a)
			},
			ChatWidth: width.Get,
			OnSetWidth: func(w string) {
				gotWidth = w
				width.Set(w)
			},
			OnOpenPath:     func(p string) { gotTab = p },
			ProviderErrors: func() int { return 1 },
			Settings: func() *apitypes.Settings {
				return &apitypes.Settings{Providers: []apitypes.Provider{{Id: "openai", Name: "OpenAI"}}}
			},
			Models: func() []apitypes.Model {
				return []apitypes.Model{{Provider: "openai", Id: "gpt-5", Name: "GPT-5"}}
			},
			DefaultBot: func() *apitypes.Bot { return defBot },
			OnSaveContextWindow: func(v *int64) error {
				savedCtx = v
				return nil
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-general-page", 5*time.Second)
	app.WaitFor("id:settings-tab-bar", 5*time.Second)
	app.WaitFor("id:settings-provider-error-dot", 5*time.Second)

	app.Press("id:settings-theme-dark")
	if gotAppearance != core.AppearanceDark {
		t.Fatalf("appearance = %v, want dark", gotAppearance)
	}

	app.Press("id:settings-wide-width-switch")
	if gotWidth != "wide" {
		t.Fatalf("chatWidth = %q, want wide", gotWidth)
	}

	app.Press("id:settings-tab-providers")
	if gotTab != "/settings/providers" {
		t.Fatalf("tab = %q, want /settings/providers", gotTab)
	}

	app.Press("id:settings-edit-context")
	app.WaitFor("id:settings-context-input", 5*time.Second)
	app.Type("id:settings-context-input", "128000")
	app.Press("id:settings-context-save")
	if savedCtx == nil || *savedCtx != 128000 {
		t.Fatalf("savedCtx = %v, want 128000", savedCtx)
	}
}
