//go:build !js

package settings

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/internal/apitypes"
)

func TestSettingsRunnersListFilterDesktopAndPreviews(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless runners contract")
	}

	var openedPath, testedID, savedDomain string
	host := "dev.example.com"
	ver := "0.35.0"
	plat := "linux"

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return RunnersPage(cx, RunnersProps{
			ServerVersion: func() string { return "0.36.0" },
			OnOpenPath:    func(p string) { openedPath = p },
			Runners: func() []apitypes.Runner {
				return []apitypes.Runner{
					{
						Id: "m1", Name: "Studio Mac", Kind: apitypes.RunnerKindRunner,
						Runner: &apitypes.RunnerStatus{Online: true, Version: &ver},
					},
					{
						Id: "ssh1", Name: "Dev Box", Kind: apitypes.RunnerKindSsh,
						Config: apitypes.RunnerConfig{Host: &host},
					},
				}
			},
			OnTestRunner: func(id string, done func(*apitypes.RunnerTestResult, error)) {
				testedID = id
				done(&apitypes.RunnerTestResult{Ok: true, Platform: &plat}, nil)
			},
			OnLoadPreview: func(done func(*apitypes.PreviewSettings, error)) {
				done(&apitypes.PreviewSettings{Domain: ""}, nil)
			},
			OnSavePreview: func(domain string, done func(*apitypes.PreviewSettings, error)) {
				savedDomain = domain
				done(&apitypes.PreviewSettings{Domain: domain}, nil)
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-runners-page", 5*time.Second)
	app.Find("id:settings-runner-row-local")
	app.Find("id:settings-runner-row-m1")
	app.Find("id:settings-runner-row-ssh1")
	app.Find("text:Update available")

	// Desktop handoff uses Web Surface query route.
	app.Press("id:settings-runner-desktop-m1")
	if openedPath != "/settings/runners?desktop=m1" {
		t.Fatalf("openedPath = %q, want /settings/runners?desktop=m1", openedPath)
	}

	// Test SSH connection.
	app.Press("id:settings-runner-test-ssh1")
	if testedID != "ssh1" {
		t.Fatalf("testedID = %q, want ssh1", testedID)
	}
	app.WaitFor("text:Connected", 5*time.Second)

	// Filter to attention hides Local and SSH.
	app.Press("id:settings-runners-filter-attention")
	app.WaitForGone("id:settings-runner-row-local", 5*time.Second)
	app.Find("id:settings-runner-row-m1")

	// Expand HTTPS previews, load, and save.
	app.Press("id:settings-runners-previews-toggle")
	app.WaitFor("id:settings-runners-previews-input", 5*time.Second)
	app.Type("id:settings-runners-previews-input", "preview.example.com")
	app.Press("id:settings-runners-previews-save")
	if savedDomain != "preview.example.com" {
		t.Fatalf("savedDomain = %q, want preview.example.com", savedDomain)
	}
}

func TestSettingsRunnersCreatePairAndRemoveGuard(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless runners CRUD contract")
	}

	var createdKind apitypes.RunnerKind
	var issuedID string
	var deletedID string
	rid := "m-busy"

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return RunnersPage(cx, RunnersProps{
			Origin: func() string { return "https://dex.example.com" },
			Settings: func() *apitypes.Settings {
				return &apitypes.Settings{
					Providers: []apitypes.Provider{
						{Id: "claude-busy", Name: "Claude", Api: "oar", RunnerId: &rid},
					},
				}
			},
			Runners: func() []apitypes.Runner {
				return []apitypes.Runner{
					{Id: "m-busy", Name: "Busy Machine", Kind: apitypes.RunnerKindRunner},
					{Id: "ssh-free", Name: "Free SSH", Kind: apitypes.RunnerKindSsh},
				}
			},
			OnCreateRunner: func(input apitypes.RunnerInput, done func(*apitypes.Runner, error)) {
				createdKind = input.Kind
				done(&apitypes.Runner{Id: "m-new", Name: input.Name, Kind: input.Kind}, nil)
			},
			OnIssueCode: func(id string, done func(*RunnerPairingCode, error)) {
				issuedID = id
				done(&RunnerPairingCode{Code: "ABCDEFGHIJ0123456789"}, nil)
			},
			OnDeleteRunner: func(id string, _ []apitypes.Bot, _ string, done func(error)) {
				deletedID = id
				done(nil)
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-runners-page", 5*time.Second)

	// Create a Machine runner and generate pairing code.
	app.Press("id:settings-runners-add")
	app.WaitFor("id:settings-runner-name-input", 5*time.Second)
	app.Type("id:settings-runner-name-input", "Build Box")
	app.Press("id:settings-runner-save")
	app.WaitFor("id:settings-runner-issue-code", 5*time.Second)
	app.Press("id:settings-runner-issue-code")
	app.WaitFor("id:settings-runner-pairing-cmd", 5*time.Second)
	if createdKind != apitypes.RunnerKindRunner || issuedID != "m-new" {
		t.Fatalf("create/pair mismatch: kind=%q issuedID=%q", createdKind, issuedID)
	}
	app.Key("escape")
	app.WaitForGone("id:settings-runner-issue-code", 5*time.Second)

	// Removing a Machine used by an OAR provider is blocked.
	app.Press("id:settings-runner-edit-m-busy")
	app.WaitFor("id:settings-runner-remove", 5*time.Second)
	app.Press("id:settings-runner-remove")
	app.WaitFor("text:Remove the CLI providers that use this Machine first.", 5*time.Second)
	app.Key("escape")
	app.WaitForGone("text:Remove the CLI providers that use this Machine first.", 5*time.Second)
	app.Key("escape")
	app.WaitForGone("id:settings-runner-remove", 5*time.Second)

	// Removing an unused SSH runner succeeds.
	app.Press("id:settings-runner-edit-ssh-free")
	app.WaitFor("id:settings-runner-remove", 5*time.Second)
	app.Press("id:settings-runner-remove")
	app.WaitFor("id:settings-runner-confirm-remove", 5*time.Second)
	app.Press("id:settings-runner-confirm-remove")
	app.WaitForGone("id:settings-runner-confirm-remove", 5*time.Second)
	if deletedID != "ssh-free" {
		t.Fatalf("deletedID = %q, want ssh-free", deletedID)
	}
}
