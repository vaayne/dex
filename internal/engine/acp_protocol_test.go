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
	got, err := catalog.renderPrompt(t.Context(), extensions, nil, 42)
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

func TestUserSeesAcpFailureWithAStructuredStopError(t *testing.T) {
	t.Parallel()
	a, pin := newACPFixture(t)
	fixture := strings.Replace(acpFixture, `        *'"text":"max-tokens"'*)`, `        *'"text":"structured-error"'*)
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"error","background":[],"error":{"code":-32603,"message":"Model failed"}}'
          exit 0 ;;
        *'"text":"string-error"'*)
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"error","background":[],"error":"Quota exceeded\nTry later"}'
          exit 0 ;;
        *'"text":"notice-error"'*)
          update '{"sessionUpdate":"notice","message":"Upstream 503"}'
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"error","background":[]}'
          exit 0 ;;
        *'"text":"max-tokens"'*)`, 1)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		prompt string
		want   string
	}{
		{"structured-error", "The ACP turn ended with error (code -32603): Model failed"},
		{"string-error", "The ACP turn ended with error: Quota exceeded Try later"},
		{"notice-error", "The ACP turn ended with error: Upstream 503"},
	}
	for _, tc := range cases {
		casePin := pin
		casePin.ExternalID = ""
		if _, failure := runACPFixture(t, a, &casePin, tc.prompt); failure != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.prompt, failure, tc.want)
		}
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
	answer, failure := runACPFixture(t, a, &pin, "hello")
	if failure != "" || answer != "fixture answer" {
		t.Fatalf("reply = %q, failure = %q", answer, failure)
	}
}

func TestUserCannotPromptAfterAcpRejectsTheSelectedModel(t *testing.T) {
	t.Parallel()
	a, pin := newACPFixture(t)
	pin.ModelID = "two"
	if answer, failure := runACPFixture(t, a, &pin, "hello"); answer != "" || failure != "ACP could not apply the selected model, thinking level, or mode." {
		t.Fatalf("reply = %q, failure = %q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(pin.Cwd, "prompted")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the CLI received a prompt after it rejected the configuration: %v", err)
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

func TestUserSelectsLegacyAcpModels(t *testing.T) {
	t.Parallel()
	a, pin := newACPv1Fixture(t)
	if err := os.WriteFile(filepath.Join(pin.Cwd, "v1-legacy"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := strings.NewReplacer(`[ "$PATH" = /usr/bin:/bin ]`, `:`, `[ -e v1 ]`, `true`, `[ -e v1-legacy ]`, `true`).Replace(acpFixture)
	if err := os.WriteFile(pin.Command, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	models, err := a.Catalog.ListProviderModels(t.Context(), ProviderSettings{ID: "fixture", API: "acp", Command: pin.Command, Args: pin.Args})
	if err != nil || !slices.Equal(models, []ListedModel{{ID: "one", Name: "one"}, {ID: "two", Name: "Model Two"}}) {
		t.Fatalf("legacy models = %+v, %v", models, err)
	}

	// The first turn needs the legacy setter. Resume already reports the selected model.
	pin.ModelID = "two"
	for _, want := range []string{"fixture new: two low", "fixture resumed: two low"} {
		if answer, failure := runACPFixture(t, a, &pin, "hello"); failure != "" || answer != want {
			t.Fatalf("reply = %q, failure = %q; want %q", answer, failure, want)
		}
	}
}
