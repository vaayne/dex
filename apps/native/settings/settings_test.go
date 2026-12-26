//go:build !js

package settings

import (
	"errors"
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

func TestSettingsGeneralDesktopSection(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless desktop settings contract")
	}

	var gotLogin bool
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		login := core.NewSignal(cx, false)
		return GeneralPage(cx, Props{
			Appearance:      func() core.Appearance { return core.AppearanceSystem },
			OnSetAppearance: func(core.Appearance) {},
			ChatWidth:       func() string { return "centered" },
			OnSetWidth:      func(string) {},
			Desktop: &DesktopProps{
				LaunchAtLogin: login.Get,
				OnSetLaunchAtLogin: func(on bool) {
					gotLogin = on
					login.Set(on)
				},
				HotKeys: func() []DesktopHotKey {
					return []DesktopHotKey{
						{Action: "show", Shortcut: "⌃⌥⌘D", State: "registered"},
						{Action: "quickAsk", Shortcut: "⌃⌥⌘Space", State: "taken"},
					}
				},
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-launch-at-login", 5*time.Second)
	app.Find("text:Show Dex")
	app.Find("text:Quick Ask")
	app.Find("text:In use by another app.")
	app.Press("id:settings-launch-at-login")
	if !gotLogin {
		t.Fatal("expected Launch at login switch to set true")
	}
}

func TestSettingsPromptsCRUDAndConflict(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless prompts contract")
	}

	errConflict := errors.New("conflict")
	var created apitypes.PromptInput
	var updated apitypes.PromptUpdate
	var deletedID string
	var updateAttempts int

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		list := core.NewSignalFunc(cx, []apitypes.PromptSummary{{Id: "p1", Name: "review"}}, nil)
		return PromptsPage(cx, PromptsProps{
			Prompts: list.Get,
			OnLoadPrompt: func(id string, done func(*apitypes.Prompt, error)) {
				done(&apitypes.Prompt{Id: id, Name: "review", Body: "Check carefully"}, nil)
			},
			OnCreatePrompt: func(input apitypes.PromptInput, done func(error)) {
				created = input
				list.Set(append(list.GetUntracked(), apitypes.PromptSummary{Id: "p2", Name: input.Name}))
				done(nil)
			},
			OnUpdatePrompt: func(_ string, input apitypes.PromptUpdate, done func(error)) {
				updateAttempts++
				updated = input
				if updateAttempts == 1 {
					done(errConflict)
					return
				}
				done(nil)
			},
			OnDeletePrompt: func(id string, done func(error)) {
				deletedID = id
				list.Set(nil)
				done(nil)
			},
			IsConflict: func(err error) bool { return errors.Is(err, errConflict) },
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-prompts-page", 5*time.Second)
	app.Find("text:/review")

	// Create
	app.Press("id:settings-prompts-new")
	app.WaitFor("id:settings-prompt-name-input", 5*time.Second)
	app.Type("id:settings-prompt-name-input", "ship")
	app.Type("id:settings-prompt-body-input", "Run checks and ship")
	app.Press("id:settings-prompt-save")
	app.WaitFor("text:/ship", 5*time.Second)
	if created.Name != "ship" || created.Body != "Run checks and ship" {
		t.Fatalf("created = %+v, want ship", created)
	}

	// Edit with conflict then reload
	app.Press("id:settings-prompt-edit-p1")
	app.WaitFor("id:settings-prompt-name-input", 5*time.Second)
	app.Press("id:settings-prompt-save")
	app.WaitFor("id:settings-prompt-conflict", 5*time.Second)
	if updated.Expected == nil || updated.Expected.Name != "review" {
		t.Fatalf("expected conflict check payload, got %+v", updated)
	}
	app.Press("id:settings-prompt-reload")
	app.WaitForGone("id:settings-prompt-conflict", 5*time.Second)
	app.Press("id:settings-prompt-save")
	app.WaitForGone("id:settings-prompt-save", 5*time.Second)

	// Delete
	app.Press("id:settings-prompt-delete-p1")
	app.WaitFor("id:settings-prompt-confirm-delete", 5*time.Second)
	app.Press("id:settings-prompt-confirm-delete")
	app.WaitFor("id:settings-prompts-empty", 5*time.Second)
	if deletedID != "p1" {
		t.Fatalf("deletedID = %q, want p1", deletedID)
	}
}

func TestSettingsAboutSectionsAndActions(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless about contract")
	}

	var checkedApp, checkedServer, backedUp, restarted bool
	var chosenChannel apitypes.SystemUpdateChannel
	latestTag := "v0.37.0"
	reason := "dev"
	attrs := "k=v"
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return AboutPage(cx, AboutProps{
			AppInfo: func() *AppInfo {
				return &AppInfo{Version: "0.36.0", Platform: "macOS", Managed: "self", Phase: "idle"}
			},
			OnCheckAppUpdates: func() { checkedApp = true },
			IsLocal:           func() bool { return false },
			Health: func() *apitypes.Health {
				return &apitypes.Health{Version: "0.36.0", DataDir: "/tmp/dex", StartedAt: 1700000000000}
			},
			Status: func() *apitypes.SystemStatus {
				return &apitypes.SystemStatus{
					Version:         "0.36.0",
					State:           apitypes.SystemStatusStateIdle,
					UpdateChannel:   apitypes.Stable,
					UpdateAvailable: true,
					StartedAt:       1700000000000,
					Capability:      apitypes.SystemCapability{Supported: false, CanRestart: true, Reason: &reason},
					Latest:          &apitypes.SystemRelease{Tag: latestTag},
					Backups:         []apitypes.SystemBackup{{Name: "control-1.sqlite", SizeBytes: 2048, CreatedAt: 1700000000000}},
				}
			},
			OnSetChannel:  func(ch apitypes.SystemUpdateChannel, done func(error)) { chosenChannel = ch; done(nil) },
			OnCheckUpdate: func(done func(error)) { checkedServer = true; done(nil) },
			OnRestart:     func(_ bool, done func(error)) { restarted = true; done(nil) },
			OnBackup:      func(done func(error)) { backedUp = true; done(nil) },
			OnLoadLogs: func(done func(*apitypes.SystemLogs, error)) {
				done(&apitypes.SystemLogs{Entries: []apitypes.SystemLogEntry{{Seq: 1, Level: "WARN", Message: "sample log", Attrs: &attrs, Time: 1700000000000}}}, nil)
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-about-page", 5*time.Second)
	app.Find("role:header This app")
	app.Find("role:header This server")
	app.Find("text:control-1.sqlite")
	app.Find("text:tmp/dex")

	app.Press("id:settings-about-check-app")
	app.Press("id:settings-about-check-server")
	app.Press("id:settings-about-channel-prerelease")
	app.Press("id:settings-about-backup")
	app.Press("id:settings-about-restart")
	app.WaitFor("id:settings-about-confirm-restart", 5*time.Second)
	app.Press("id:settings-about-confirm-restart")
	app.Press("id:settings-about-toggle-logs")
	app.WaitFor("id:settings-about-logs-list", 5*time.Second)
	app.Find("text:sample log k=v")

	if !checkedApp || !checkedServer || !backedUp || !restarted || chosenChannel != apitypes.Prerelease {
		t.Fatalf("actions: checkedApp=%t checkedServer=%t backedUp=%t restarted=%t channel=%q",
			checkedApp, checkedServer, backedUp, restarted, chosenChannel)
	}
}
