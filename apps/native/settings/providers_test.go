//go:build !js

package settings

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/internal/apitypes"
)

func TestSettingsProvidersListRetryAndGroups(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless providers contract")
	}

	errMsg := "timeout"
	rt := "claude"
	th := 90
	var retriedID string
	var savedGroups []apitypes.ProviderGroup

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ProvidersPage(cx, ProvidersProps{
			Settings: func() *apitypes.Settings {
				return &apitypes.Settings{
					Apis: map[string]string{
						"openai-completions": "OpenAI Completions",
					},
					Providers: []apitypes.Provider{
						{Id: "claude-a", Name: "Claude A", Api: "oar", Args: &rt, Models: []string{}},
						{Id: "claude-b", Name: "Claude B", Api: "oar", Args: &rt, Models: []string{}, Error: &errMsg},
					},
					ProviderGroups: []apitypes.ProviderGroup{
						{Runtime: "claude", Members: []string{"claude-a", "claude-b"}, Threshold: &th},
					},
				}
			},
			QuotaText: func(pid string) (string, bool) {
				if pid == "claude-a" {
					return "5h 42%", false
				}
				return "", false
			},
			OnSaveProvider: func(pid string, _ apitypes.ProviderInput, done func(*apitypes.Provider, error)) {
				retriedID = pid
				done(&apitypes.Provider{Id: pid, Name: "Claude B", Api: "oar"}, nil)
			},
			OnSaveProviderGroups: func(groups []apitypes.ProviderGroup, done func(error)) {
				savedGroups = groups
				done(nil)
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-providers-page", 5*time.Second)
	app.Find("id:settings-provider-row-claude-b")
	app.Find("text:5h 42%")
	app.Press("id:settings-provider-retry-claude-b")
	if retriedID != "claude-b" {
		t.Fatalf("retriedID = %q, want claude-b", retriedID)
	}

	app.Press("id:settings-group-claude-up-claude-b")
	app.Press("id:settings-provider-groups-save")
	if len(savedGroups) != 1 || !slices.Equal(savedGroups[0].Members, []string{"claude-b", "claude-a"}) {
		t.Fatalf("savedGroups = %+v, want [claude-b claude-a]", savedGroups)
	}
}

func TestSettingsProvidersAddPresetAndRemoveWithReplacement(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("headless providers CRUD contract")
	}

	var savedID string
	var savedInput apitypes.ProviderInput
	var fetchedModels bool
	var deletedID string
	var replacementID string

	botID := "default"
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ProvidersPage(cx, ProvidersProps{
			Settings: func() *apitypes.Settings {
				return &apitypes.Settings{
					Apis: map[string]string{
						"openai-completions": "OpenAI Completions",
						"openai-responses":   "OpenAI Responses",
					},
					Providers: []apitypes.Provider{
						{Id: "custom-a", Name: "Custom A", Api: "openai-completions", BaseUrl: "http://127.0.0.1:1234/v1", Models: []string{}},
					},
				}
			},
			Bots: func() []apitypes.Bot {
				return []apitypes.Bot{{Id: &botID, Name: "Dex", Provider: "custom-a", ModelId: "m1"}}
			},
			OnListProviderModels: func(_ apitypes.ProviderModelsInput, done func([]apitypes.ProviderModel, error)) {
				fetchedModels = true
				done([]apitypes.ProviderModel{{Id: "qwen3", Name: "Qwen 3"}}, nil)
			},
			OnSaveProvider: func(pid string, input apitypes.ProviderInput, done func(*apitypes.Provider, error)) {
				savedID = pid
				savedInput = input
				done(&apitypes.Provider{Id: pid, Name: "Ollama", Api: input.Api}, nil)
			},
			OnListReplacementModels: func(_ string, done func([]apitypes.Model, error)) {
				done([]apitypes.Model{{Provider: "openai", Id: "gpt-5", Name: "GPT-5"}}, nil)
			},
			OnDeleteProvider: func(pid string, _ []apitypes.Bot, replacement *apitypes.Model, done func(error)) {
				deletedID = pid
				if replacement != nil {
					replacementID = replacement.Provider + "/" + replacement.Id
				}
				done(nil)
			},
		})
	}, nsgotest.Size(1280, 800), nsgotest.Environment(core.Environment{OS: core.OSWeb, Idiom: core.IdiomDesktop}))

	app.WaitFor("id:settings-providers-page", 5*time.Second)

	// Add via Ollama preset + fetch models + save.
	app.Press("id:settings-providers-add")
	app.WaitFor("id:settings-provider-preset-ollama", 5*time.Second)
	app.Press("id:settings-provider-preset-ollama")
	app.Press("id:settings-provider-fetch-models")
	app.Press("id:settings-provider-save")
	app.WaitForGone("id:settings-provider-save", 5*time.Second)
	if !fetchedModels || savedID != "ollama" || savedInput.BaseUrl == nil || *savedInput.BaseUrl != "http://127.0.0.1:11434/v1" {
		t.Fatalf("save mismatch: fetched=%t id=%q input=%+v", fetchedModels, savedID, savedInput)
	}

	// Edit existing provider and remove it.
	app.Press("id:settings-provider-edit-custom-a")
	app.WaitFor("id:settings-provider-remove", 5*time.Second)
	app.Press("id:settings-provider-remove")
	app.WaitFor("id:settings-provider-confirm-remove", 5*time.Second)
	app.Press("id:settings-provider-confirm-remove")
	app.WaitForGone("id:settings-provider-confirm-remove", 5*time.Second)
	if deletedID != "custom-a" || replacementID != "" {
		t.Fatalf("delete mismatch: deletedID=%q replacementID=%q", deletedID, replacementID)
	}
}
