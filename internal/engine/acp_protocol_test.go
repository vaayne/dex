package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/durable"
)

func TestUserAcpPromptSharesOnlyAuditedSections(t *testing.T) {
	t.Parallel()
	// Given extensions that replace both a shared section and a private one.
	catalog := acpCatalog{tools: newAcpTools()}
	section := func(key, text string) *durable.PromptSection {
		return &durable.PromptSection{Key: key, Render: func(_ context.Context, input durable.PromptInput) (*string, error) {
			if input.ConversationId != 42 {
				return nil, errors.New("unexpected conversation")
			}
			return new(text), nil
		}}
	}
	failing := &durable.PromptSection{Key: "session-rules", Render: func(context.Context, durable.PromptInput) (*string, error) {
		return nil, errors.New("section failed")
	}}
	extensions := []*Extension{
		{Sections: []*durable.PromptSection{
			catalog.tools.ExposeSection(section("front-desk", "shared original")),
			section("memory-rules", "private original"),
			catalog.tools.ExposeSection(failing),
			catalog.tools.ExposeSection(section("work-loop", "shared rules")),
		}},
		{Sections: []*durable.PromptSection{
			section("front-desk", "private replacement"),
			catalog.tools.ExposeSection(section("memory-rules", "shared replacement")),
		}},
	}

	// When ACP renders the prompt, only the final shared registrations can appear.
	got, err := catalog.renderPrompt(t.Context(), extensions, 42)
	const want = "<memory-rules>\nshared replacement\n</memory-rules>\n\n<work-loop>\nshared rules\n</work-loop>"
	if err != nil || got != want {
		t.Fatalf("ACP prompt = %q (%v), want %q", got, err, want)
	}
}

func TestUserReceivesABoundedAcpPatch(t *testing.T) {
	t.Parallel()
	a, pin := newACPFixture(t)
	fixture := strings.Replace(acpFixture, `        *'"text":"tool-diff"'*)`, `        *'"text":"tool-diff"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"diff","changes":[{"operation":"modify","path":"/project/note"}],"patch":{"format":"git_patch","text":"`+strings.Repeat("p", 40<<10)+`"}}]}'
          ;;
        *'"text":"unused-diff"'*)`, 1)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	var patch string
	_, failure := runACPFixtureStream(t.Context(), a, &pin, "tool-diff", AcpStream{OnTool: func(u AcpToolUpdate) {
		if u.Output != nil {
			patch = *u.Output
		}
	}})
	if failure != "" || patch != strings.Repeat("p", 32<<10) {
		t.Fatalf("expected the first 32 KiB of the patch, got %d bytes (failure %q)", len(patch), failure)
	}
}

func TestUserReceivesAcpCompactionUpdatesSeparatelyFromUsage(t *testing.T) {
	t.Parallel()
	a, pin := newACPFixture(t)
	fixture := strings.Replace(acpFixture, `        *'"text":"tool-content-patch"'*)`, `        *'"text":"compact"'*)
          update '{"sessionUpdate":"usage_update","used":10,"size":100}'
          update '{"sessionUpdate":"compaction_update","compactionId":"compaction","status":"in_progress","used":50,"size":500}'
          update '{"sessionUpdate":"compaction_update","compactionId":"compaction","status":"failed","error":"No room"}'
          update '{"sessionUpdate":"compaction_update","compactionId":"next","status":"cancelled"}'
          update '{"sessionUpdate":"compaction_update","compactionId":"last","status":"completed"}' ;;
        *'"text":"tool-content-patch"'*)`, 1)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	var usage []int64
	var states []string
	hooks := fixtureAcpHooks(&pin)
	hooks.OnMetadata = func(update AcpMetadata) {
		if update.Usage != nil {
			usage = append(usage, update.Usage.Used)
		}
	}
	stream := AcpStream{OnCompaction: func(update AcpCompactionUpdate) {
		state := update.ID + ":" + update.Status
		if update.Error != nil {
			state += ":" + *update.Error
		}
		states = append(states, state)
	}}
	_, failure := a.PromptAcp(t.Context(), pin, AcpPrompt{Handoff: func() string { return "compact" }}, stream, hooks)
	want := []string{"compaction:in_progress", "compaction:failed:No room", "next:cancelled", "last:completed"}
	if failure != "" || !slices.Equal(states, want) || !slices.Equal(usage, []int64{10}) {
		t.Fatalf("compaction updates = %v, usage = %v, failure = %q", states, usage, failure)
	}
}

func TestUserSeesAcpFailureWithAStructuredStopError(t *testing.T) {
	t.Parallel()
	a, pin := newACPFixture(t)
	fixture := strings.Replace(acpFixture, `        *'"text":"max-tokens"'*)`, `        *'"text":"structured-error"'*)
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"error","background":[],"error":{"code":-32603,"message":"Model failed"}}'
          exit 0 ;;
        *'"text":"max-tokens"'*)`, 1)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, failure := runACPFixture(t, a, &pin, "structured-error"); failure != `The ACP turn ended with stop reason "error".` {
		t.Fatalf("the accepted prompt ended with idle/error, got %q", failure)
	}
}

func TestUserNegotiatesAcpPromptCapabilities(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, hello string
		version     int
		image       bool
	}{
		{"v2 image", `"protocolVersion":2,"capabilities":{"session":{"prompt":{"image":{}}}}`, 2, true},
		{"v2 ignores v1 fields", `"protocolVersion":2,"capabilities":{"session":{"prompt":{"image":true}}},"agentCapabilities":{"promptCapabilities":{"image":true}}`, 2, false},
		{"v1 image", `"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}},"promptCapabilities":{"image":true}}`, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, pin := newACPFixture(t)
			fixture := strings.NewReplacer(
				`[ "$PATH" = /usr/bin:/bin ]`, `:`,
				`"protocolVersion":2,"capabilities":{"session":{}}`, tc.hello,
				`"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}`, tc.hello,
			).Replace(acpFixture)
			if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.version == 1 {
				if err := os.WriteFile(filepath.Join(pin.Cwd, "v1"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p := ProviderSettings{ID: "fixture", API: "acp", Command: pin.Command, Args: pin.Args}
			_, discovery, err := a.Catalog.fetchACPModels(t.Context(), p)
			if err != nil || discovery.protocolVersion != tc.version || discovery.imagePrompt != tc.image {
				t.Fatalf("catalog negotiation = %+v, %v", discovery.acpCapabilities, err)
			}
			var metadata AcpMetadata
			hooks := fixtureAcpHooks(&pin)
			hooks.OnMetadata = metadata.Merge
			_, failure := a.PromptAcp(t.Context(), pin, AcpPrompt{Handoff: func() string { return "hello" }}, AcpStream{}, hooks)
			if failure != "" || metadata.ProtocolVersion != tc.version || metadata.ImagePrompt != tc.image {
				t.Fatalf("runtime negotiation = %+v, %q", metadata, failure)
			}
		})
	}
}

func TestUserSelectsAcpOptionsReportedDuringV2Setup(t *testing.T) {
	t.Parallel()
	// Given a CLI that reports model options in notifications during both setup calls.
	a, pin := newACPFixture(t)
	fixture := strings.NewReplacer(
		`reply '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture-session","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}}'`,
		`update '{"sessionUpdate":"config_option_update","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"}]}]}'
      response '"result":{"sessionId":"fixture-session"}'`,
		`response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"two","options":[{"value":"one"},{"value":"two"}]}]}'`,
		`update '{"sessionUpdate":"config_option_update","configOptions":[{"configId":"model","type":"select","currentValue":"two","options":[{"value":"two"}]}]}'
          response '"result":{}'`,
	).Replace(acpFixture)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pin.Cwd, "resume-options"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pin.ModelID = "two"
	var models []string
	hooks := fixtureAcpHooks(&pin)
	hooks.OnMetadata = func(update AcpMetadata) {
		if update.Config != nil {
			models = append(models, update.Config.ModelID)
		}
	}

	// When Dex starts a turn, it uses the latest options before sending the prompt.
	answer, failure := a.PromptAcp(t.Context(), pin, AcpPrompt{Handoff: func() string { return "hello" }}, AcpStream{}, hooks)
	if failure != "" || answer != "fixture answer" || !slices.Equal(models, []string{"one", "two"}) {
		t.Fatalf("reply = %q, failure = %q, reported models = %v", answer, failure, models)
	}
}

func TestUserDoesNotUseAcpV2OptionsOmittedOnResume(t *testing.T) {
	t.Parallel()
	// The CLI advertises model two on create but neither lists nor updates options on resume.
	a, pin := newACPFixture(t)
	if err := os.WriteFile(filepath.Join(pin.Cwd, "resume-no-options"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pin.ModelID = "two"
	_, failure := runACPFixture(t, a, &pin, "hello")
	if failure != `ACP option is not available: model "two"` {
		t.Fatalf("expected Dex to reject the unavailable model without a setter, got %q", failure)
	}
}

func TestUserKeepsAcpV1ModeReportedWithoutAnOptionsList(t *testing.T) {
	t.Parallel()
	a, pin := newACPv1Fixture(t)
	fixture := strings.Replace(acpFixture, `      options=$(v1Session)
      update '{"sessionUpdate":"config_option_update","configOptions":'"${options#*'"configOptions":'}"`, `      mode=plan
      update '{"sessionUpdate":"current_mode_update","currentModeId":"plan"}'`, 1)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, failure := runACPFixture(t, a, &pin, "create"); failure != "" {
		t.Fatal(failure)
	}
	if err := os.WriteFile(filepath.Join(pin.Cwd, "v1-load"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pin.Mode = "plan"
	if answer, failure := runACPFixture(t, a, &pin, "resume"); failure != "" || answer != "fixture resumed: one low plan" {
		t.Fatalf("expected the existing mode to work without a setter, got %q, %q", answer, failure)
	}
}

func TestUserSelectsLegacyAcpOptionsAndReceivesLiveChanges(t *testing.T) {
	t.Parallel()
	// Given a v1 CLI that exposes legacy models and modes and sends updates in all three RPC phases.
	a, pin := newACPv1Fixture(t)
	if err := os.WriteFile(filepath.Join(pin.Cwd, "v1-legacy"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := strings.NewReplacer(`[ "$PATH" = /usr/bin:/bin ]`, `:`, `[ -e v1 ]`, `true`, `[ -e v1-legacy ]`, `true`).Replace(acpFixture)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	models, discovery, err := a.Catalog.fetchACPModels(t.Context(), ProviderSettings{ID: "fixture", API: "acp", Command: pin.Command, Args: pin.Args})
	if err != nil || len(models) != 2 || models[1].ID != "two" || models[1].DisplayName != "Model Two" ||
		len(discovery.modes) != 2 || discovery.modes[1].ID != "plan" {
		t.Fatalf("legacy models and modes = %+v, %+v, %v", models, discovery.modes, err)
	}
	pin.ModelID, pin.Mode = "two", "plan"
	var configs []AcpCurrentConfig
	hooks := fixtureAcpHooks(&pin)
	hooks.OnMetadata = func(update AcpMetadata) {
		if update.Config != nil {
			configs = append(configs, *update.Config)
		}
	}

	// When Dex creates the session, both legacy setters take effect.
	prompt := AcpPrompt{Text: "hello", Handoff: func() string { return "hello" }}
	answer, failure := a.PromptAcp(t.Context(), pin, prompt, AcpStream{}, hooks)
	if failure != "" || answer != "fixture new: two low plan" {
		t.Fatalf("first reply = %q, %q", answer, failure)
	}
	if !slices.Contains(configs, AcpCurrentConfig{ModelID: "one", Mode: "review"}) {
		t.Fatalf("missing current mode update from session/new: %+v", configs)
	}

	// Then resume uses the config and mode updates without sending duplicate setters.
	configs = nil
	answer, failure = a.PromptAcp(t.Context(), pin, prompt, AcpStream{}, hooks)
	if failure != "" || answer != "fixture resumed: two low plan" {
		t.Fatalf("resumed reply = %q, %q", answer, failure)
	}
	if !slices.Equal(configs, []AcpCurrentConfig{{"two", "plan"}, {"live", "plan"}, {"live", "live-mode"}}) {
		t.Fatalf("resumed and live CLI configuration = %+v", configs)
	}
}
