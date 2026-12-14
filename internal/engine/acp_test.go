package engine

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/acpproc/acptest"
)

//go:embed testdata/acp-protocol.sh
var acpScript string

var acpFixture = acptest.Shell(acpScript)

func TestUserFindsLocalCLIFromLoginEnvBeforeOpeningBot(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"detect", "probe"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			program := filepath.Join(dir, "gemini")
			fixture := strings.NewReplacer(`[ "$*" = acp ]`, `[ "$*" = "" ]`, `[ "$PATH" = /usr/bin:/bin ]`, `:`).Replace(acpFixture)
			if err := os.WriteFile(program, []byte(fixture), 0700); err != nil {
				t.Fatal(err)
			}
			catalog := &Catalog{hostEnv: newToolEnv(t.TempDir(), map[string]string{"PATH": t.TempDir()},
				func(context.Context, map[string]string) (map[string]string, error) {
					return map[string]string{"PATH": dir}, nil
				})}
			if action == "detect" {
				if clis := catalog.DetectLocalCLIs(t.Context()); !slices.ContainsFunc(clis, func(cli DetectedCLI) bool {
					return cli.ID == "gemini" && cli.Args == "--acp" && cli.Detected && cli.Path == program
				}) {
					t.Fatalf("login-shell Gemini was not detected: %+v", clis)
				}
				return
			}
			models, err := catalog.ListProviderModels(t.Context(), ProviderSettings{Command: "gemini", API: "acp"})
			if err != nil || !slices.Equal(models, []ListedModel{{ID: "one", Name: "one"}, {ID: "two", Name: "two"}}) {
				t.Fatalf("models from login PATH: %+v, %v", models, err)
			}
		})
	}
}

func newACPFixture(t *testing.T) (*Bots, AcpBinding) {
	t.Helper()
	dir := t.TempDir()
	program := filepath.Join(dir, "fixture-cli")
	if err := os.WriteFile(program, []byte(acpFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "project-link")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	unsafePath := ".:" + alias + ":" + dir
	a := coreEngine(t, Config{
		BaseEnv: map[string]string{"PATH": unsafePath + ":/usr/bin:/bin", "DEX_FIXTURE_SECRET": "private"},
		LoginEnv: func(context.Context, map[string]string) (map[string]string, error) {
			return map[string]string{"PATH": unsafePath}, nil
		},
		AcpTimeout: 15 * time.Second,
	})
	a.env.load(t.Context())
	binding, err := a.PinAcp(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	binding.Command, binding.Args = program, "acp"
	return a, binding
}

func runACPFixture(t *testing.T, a *Bots, binding *AcpBinding, text string) (answer, failure string) {
	t.Helper()
	return runACPFixtureStream(t.Context(), a, binding, text, AcpStream{})
}

func runACPFixtureStream(ctx context.Context, a *Bots, binding *AcpBinding, text string, stream AcpStream) (answer, failure string) {
	return a.PromptAcp(ctx, *binding, AcpPrompt{Text: text, Handoff: func() string { return text }}, stream, fixtureAcpHooks(binding))
}

func fixtureAcpHooks(binding *AcpBinding) AcpTurnHooks {
	return AcpTurnHooks{
		SetGroup: func(_ context.Context, old, next int) error {
			if binding.ProcessGroup != old {
				return fmt.Errorf("process group is %d, expected %d", binding.ProcessGroup, old)
			}
			binding.ProcessGroup = next
			return nil
		},
		ClaimCreation: func(context.Context) error {
			if binding.CreationStarted {
				return errors.New("session creation was already started")
			}
			binding.CreationStarted = true
			return nil
		},
		ConfirmCreation: func(_ context.Context, id string) error {
			if !binding.CreationStarted || binding.ExternalID != "" {
				return errors.New("unexpected session confirmation")
			}
			binding.ExternalID = id
			return nil
		},
		SetInput: func(context.Context, int64) error { return nil },
		Log:      slog.New(slog.DiscardHandler),
		Revoke:   func() {},
	}
}

func TestAcpCatalogDiscoversSessionOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, response string
		v1             bool
		ids, names     []string
		levels         []ai.ModelThinkingLevel
	}{
		{
			name:     "config options",
			response: `{"sessionId":"discovery","configOptions":[{"configId":"mode","category":"other","type":"select","options":[{"value":"wrong"}]},{"configId":"model","type":"select","options":[{"value":"fallback"}]},{"id":"legacy","category":"model","type":"select","options":[{"value":"wrong"}]},{"configId":"llm","id":42,"category":"model","type":"select","options":[{"groupId":"recommended","name":"Recommended","options":[{"value":"one","name":"Model One"},{"value":"two"}]}]},{"configId":"fast","type":"boolean","currentValue":false},{"configId":"thought_level","type":"select","options":[{"value":"low"},{"value":"high"},{"value":"xhigh"},{"value":"unknown"}]}]}`,
			ids:      []string{"one", "two"}, names: []string{"Model One", "two"},
			levels: []ai.ModelThinkingLevel{ai.ThinkingLow, ai.ThinkingHigh, ai.ThinkingXHigh},
		},
		{
			name: "v1 option IDs", v1: true,
			response: `{"sessionId":"discovery","configOptions":[{"id":"llm","category":"model","type":"select","options":[{"value":"one","name":"Model One"}]},{"id":"thought_level","type":"select","options":[{"value":"high"}]}]}`,
			ids:      []string{"one"}, names: []string{"Model One"},
			levels: []ai.ModelThinkingLevel{ai.ThinkingHigh},
		},
		{
			name:     "ignore legacy lists",
			response: `{"sessionId":"discovery","models":{"availableModels":[{"modelId":"legacy","name":"Legacy Model"}]}}`,
			ids:      []string{"default"}, names: []string{"Fixture CLI"},
		},
		{name: "no models", response: `{"sessionId":"discovery"}`, ids: []string{"default"}, names: []string{"Fixture CLI"}},
		{name: "cannot open session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a CLI with a specific discovery response.
			program := filepath.Join(t.TempDir(), "fixture-cli")
			hello := acptest.V2
			if tc.v1 {
				hello = `"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}}`
			}
			var result string
			if tc.response != "" {
				result = `"result":` + tc.response
			}
			script := acptest.Probe(hello, result)
			if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			catalog := newCatalog(false, "")
			t.Cleanup(func() { _ = catalog.Close() })
			ctx := t.Context()
			// When the provider is registered and discovery finishes.
			op, err := catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "fixture", Name: "Fixture", API: "acp", Command: program, Args: "acp"}})
			if err != nil {
				t.Fatal(err)
			}
			if failures, err := op.Wait(ctx); err != nil || (len(failures) != 0) != (tc.response == "") {
				t.Fatalf("discovery: %v, %v", failures, err)
			}
			// Then the catalog shows the models, their exact thinking levels.
			models, err := catalog.Available(ctx)
			if err != nil {
				t.Fatal(err)
			}
			models = slices.DeleteFunc(models, func(m ModelInfo) bool { return m.Provider != "fixture" })
			if len(models) != len(tc.ids) {
				t.Fatalf("models: %+v", models)
			}
			levels := tc.levels
			if len(levels) == 0 {
				levels = []ai.ModelThinkingLevel{ai.ThinkingOff}
			}
			for i, id := range tc.ids {
				j := slices.IndexFunc(models, func(m ModelInfo) bool { return m.ID == id })
				if j < 0 || models[j].Name != tc.names[i] || models[j].Reasoning != (len(tc.levels) > 0) || !slices.Equal(models[j].ThinkingLevels, levels) {
					t.Fatalf("model %q: %+v", id, models)
				}
			}
		})
	}
}

func newACPv1Fixture(t *testing.T) (*Bots, AcpBinding) {
	t.Helper()
	a, binding := newACPFixture(t)
	if err := os.WriteFile(filepath.Join(binding.Cwd, "v1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return a, binding
}

func TestUserStartsAndResumesAcpV1WithStreamedTextAndThinking(t *testing.T) {
	t.Parallel()
	// Given an ACP v1 CLI that reports neither state nor message IDs.
	a, binding := newACPv1Fixture(t)
	binding.ModelID, binding.ThinkingLevel = "two", "high"
	// When the user sends two messages in the same session.
	for i, want := range []string{"fixture new: two high", "fixture resumed: two high"} {
		var text, thinking strings.Builder
		response := newAcpResponse(nil)
		answer, failure := runACPFixtureStream(t.Context(), a, &binding, "question", AcpStream{
			OnText:     func(delta string) { text.WriteString(delta) },
			OnThinking: func(delta string) { thinking.WriteString(delta) },
			OnTool:     func(update AcpToolUpdate) { response.tool(1, update) },
		})
		// Then the second process uses the original ID and applies the choices again.
		if answer != want || text.String() != want || thinking.String() != "Inspecting the project" || failure != "" || binding.ExternalID != "fixture-session" {
			t.Fatalf("turn %d: answer=%q, text=%q, thinking=%q, failure=%q, session=%q", i+1, answer, text.String(), thinking.String(), failure, binding.ExternalID)
		}
		// The tool card keeps the initial title and input when the CLI updates its status.
		response.finish(failure)
		items := (projection{}).assistantItems(response.msg, "answer", nil, nil, false, true)
		if len(items) != 1 || items[0].Kind != "tool" || items[0].Name != "Inspect project" || items[0].CLIKind != "read" || items[0].Status != "done" || items[0].Output != "Project inspected" || items[0].Args["path"] != "note.txt" {
			t.Fatalf("turn %d: tool cards=%+v", i+1, items)
		}
	}
}

func TestUserSeesDexToolsOfTheCLIUnderTheirDexNames(t *testing.T) {
	t.Parallel()
	// Given a CLI that calls a Dex tool, another MCP tool, and a command whose title imitates a Dex tool.
	response := newAcpResponse(nil)
	for _, update := range []AcpToolUpdate{
		{ID: "dex", Name: "mcp__dex__call_tool", Title: "dex: call_tool", Kind: "execute",
			Input:    map[string]any{"name": "session_new", "arguments": map[string]any{"message": "Child work"}},
			location: &acpToolLocation{Path: "note.txt", Line: 2}},
		{ID: "legacy", Name: "mcp__dex__session_new", Title: "dex: session_new"},
		{ID: "agy", Title: "MCP Tool call_tool", Kind: "execute", Input: map[string]any{"ServerName": "dex", "ToolName": "call_tool",
			"Arguments": map[string]any{"name": "session_new", "arguments": map[string]any{"message": "Agy work"}}}},
		{ID: "agy-call-mcp-codemode", Name: "call_mcp_tool", Title: "[MCP Tool] codemode", Kind: "execute",
			Input: map[string]any{"ServerName": "dex", "ToolName": "codemode", "Arguments": map[string]any{"code": "return 1;"}}},
		{ID: "agy-bracket-codemode", Name: "[MCP Tool] codemode", Title: "[MCP Tool] codemode", Kind: "execute",
			Input: map[string]any{"ServerName": "dex", "ToolName": "codemode", "Arguments": map[string]any{"code": "return 2;"}}},
		{ID: "agy-default-api-runner", Name: "default_api:call_mcp_tool", Title: "MCP Tool runner_read", Kind: "execute",
			Input: map[string]any{"ServerName": "dex", "ToolName": "runner_read", "Arguments": map[string]any{"runnerId": "r1", "path": "README.md"}}},
		{ID: "agy-call-tool-external", Name: "MCP Tool call_tool", Title: "MCP Tool call_tool", Kind: "execute",
			Input: map[string]any{"ServerName": "dex", "ToolName": "call_tool",
				"Arguments": map[string]any{"name": "mcp__gmail__list_messages", "arguments": map[string]any{"q": "from:alice"}}}},
		{ID: "agy-no-args", Name: "call_mcp_tool", Title: "[MCP Tool] runner_list", Kind: "execute",
			Input: map[string]any{"ServerName": "dex", "ToolName": "runner_list"}},
		{ID: "agy-nil-args", Name: "call_mcp_tool", Title: "[MCP Tool] runner_list", Kind: "execute",
			Input: map[string]any{"ServerName": "dex", "ToolName": "runner_list", "Arguments": nil}},
		{ID: "agy-gmail", Name: "call_mcp_tool", Title: "[MCP Tool] list_messages", Kind: "execute",
			Input: map[string]any{"ServerName": "gmail", "ToolName": "list_messages", "Arguments": map[string]any{"q": "hi"}}},
		{ID: "agy-other", Title: "MCP Tool session_new", Input: map[string]any{"ServerName": "notes", "ToolName": "session_new"}},
		{ID: "bash-input", Name: "Bash", Title: "Run", Input: map[string]any{"ServerName": "dex", "ToolName": "session_new"}},
		{ID: "other", Name: "mcp__notes__session_new", Title: "notes: session_new"},
		{ID: "bash", Name: "Bash", Title: "mcp__dex__session_new"},
	} {
		response.tool(1, update)
		// When the call ends, its update has no name.
		response.tool(1, AcpToolUpdate{ID: update.ID, Status: "completed", Output: new(`{"id":"7"}`)})
	}
	response.finish("")
	// Then each Dex call looks like a native call. Other calls keep the CLI title and get a CLI kind.
	items := (projection{}).assistantItems(response.msg, "answer", nil, nil, false, true)
	var names []string
	for _, item := range items {
		names = append(names, item.Name+"|"+item.CLIKind)
	}
	want := []string{
		"session_new|",
		"session_new|",
		"session_new|",
		"codemode|",
		"codemode|",
		"runner_read|",
		"mcp__gmail__list_messages|",
		"runner_list|",
		"runner_list|",
		"[MCP Tool] list_messages|execute",
		"MCP Tool session_new|other",
		"Run|other",
		"notes: session_new|other",
		"mcp__dex__session_new|other",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("tool names = %q; want %q", names, want)
	}
	if args := items[0].Args; len(args) != 1 || args["message"] != "Child work" {
		t.Fatalf("unexpected tool card arguments: %+v", args)
	}
	if args := items[2].Args; len(args) != 1 || args["message"] != "Agy work" {
		t.Fatalf("unexpected Antigravity tool card arguments: %+v", args)
	}
	if args := items[3].Args; len(args) != 1 || args["code"] != "return 1;" {
		t.Fatalf("unexpected codemode arguments: %+v", args)
	}
	if args := items[5].Args; len(args) != 2 || args["runnerId"] != "r1" || args["path"] != "README.md" {
		t.Fatalf("unexpected runner_read arguments: %+v", args)
	}
	if args := items[6].Args; len(args) != 1 || args["q"] != "from:alice" {
		t.Fatalf("unexpected call_tool external MCP arguments: %+v", args)
	}
	if len(items[7].Args) != 0 || len(items[8].Args) != 0 {
		t.Fatalf("unexpected argument-less tool arguments: %+v / %+v", items[7].Args, items[8].Args)
	}
}

func TestUserDoesNotSeeHiddenArgumentsOfADexToolThatACLICalls(t *testing.T) {
	t.Parallel()
	// Given a CLI call to a Dex tool whose arguments are hidden in native calls.
	response := newAcpResponse(nil)
	response.tool(1, AcpToolUpdate{ID: "channel", Name: "mcp__dex__call_tool", Status: "completed",
		Input: map[string]any{"name": "channel_update", "arguments": map[string]any{"token": "secret"}}})
	response.finish("")
	hide := func(name string) bool { return name == "channel_update" }
	// Then the card names the tool and shows no arguments.
	items := (projection{hideToolArguments: hide}).assistantItems(response.msg, "answer", nil, nil, false, true)
	if len(items) != 1 || items[0].Name != "channel_update" || items[0].Args != nil {
		t.Fatalf("hidden arguments shown: %+v", items)
	}
}

func TestUserLoadsAcpV1OptionsWithoutSeeingReplayedText(t *testing.T) {
	t.Parallel()
	// Given a CLI that reports options in notifications during load.
	a, binding := newACPv1Fixture(t)
	binding.ModelID = "one"
	if err := os.WriteFile(filepath.Join(binding.Cwd, "v1-load"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// When the owner sends two messages, both use the saved choices.
	for _, want := range []string{"fixture new: one low", "fixture resumed: one low"} {
		var shown strings.Builder
		answer, failure := runACPFixtureStream(t.Context(), a, &binding, "message", AcpStream{
			OnText: func(delta string) { shown.WriteString(delta) },
		})
		// The transcript shows only the new reply.
		if answer != want || shown.String() != want || failure != "" {
			t.Fatalf("answer=%q, shown=%q, failure=%q; want %q", answer, shown.String(), failure, want)
		}
	}
}

func TestUserSeesCliErrorAfterAcpV1PromptError(t *testing.T) {
	t.Parallel()
	// Given a CLI that returns a prompt error after it starts a tool call.
	a, binding := newACPv1Fixture(t)
	var tools []AcpToolUpdate
	// When the user sends a message, the CLI reports the call before the error.
	answer, failure := runACPFixtureStream(t.Context(), a, &binding, "rpc-error", AcpStream{
		OnTool: func(update AcpToolUpdate) { tools = append(tools, update) },
	})
	// Then Dex warns that the prompt may have changed the project and includes the CLI error detail.
	if answer != "" || !strings.HasPrefix(failure, acpPromptError) || !strings.Contains(failure, "private execution detail") || len(tools) != 1 || tools[0].ID != "inspect" {
		t.Fatalf("answer=%q, failure=%q, tools=%+v", answer, failure, tools)
	}
}

func TestUserGetsUnknownOutcomeAfterAcpV1Disconnect(t *testing.T) {
	t.Parallel()
	// Given a CLI that sends partial text and disconnects without a result.
	a, binding := newACPv1Fixture(t)
	var text strings.Builder
	// When the user sends a message, Dex streams the available text.
	answer, failure := runACPFixtureStream(t.Context(), a, &binding, "disconnect", AcpStream{
		OnText: func(delta string) { text.WriteString(delta) },
	})
	// Then Dex reports an unknown outcome and does not return a confirmed answer.
	if text.String() != "Partial reply" || answer != "" || failure != AcpUnknownOutcome {
		t.Fatalf("text=%q, answer=%q, failure=%q", text.String(), answer, failure)
	}
}

func TestUserWaitsForBothAcpPromptAcceptanceAndTurnEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prompt, answer, failure string }{
		{"snapshot", "fixture answer", ""},
		{"late", "fixture answer", ""},
		{"unknown-then-idle", "fixture answer", ""},
		{"max-tokens", "", "max_tokens"},
		{"null-stop", "", "no stop reason"},
		{"rejected", "", "not inserted"},
		{"no-end", "", AcpUnknownOutcome},
		{"missing-id", "", AcpUnknownOutcome},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()
			// Given a CLI that can report acceptance and state in either order.
			a, binding := newACPFixture(t)
			ctx := t.Context()
			if tc.failure == AcpUnknownOutcome {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Second)
				defer cancel()
			}
			// When the owner sends one message.
			answer, failure := runACPFixtureStream(ctx, a, &binding, tc.prompt, AcpStream{})
			// Then an idle snapshot or a response on its own cannot confirm success.
			if answer != tc.answer || (tc.failure == "" && failure != "") || !strings.Contains(failure, tc.failure) {
				t.Fatalf("answer=%q, failure=%q; want answer=%q, failure containing %q", answer, failure, tc.answer, tc.failure)
			}
			if tc.prompt == "max-tokens" || tc.prompt == "null-stop" {
				if _, err := os.Stat(filepath.Join(binding.Cwd, "saved-session")); err != nil {
					t.Fatalf("CLI could not save after a known failed turn: %v", err)
				}
			}
		})
	}
}

func TestUserCannotPromptAnIncompatibleOrBusyAcpSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ marker, failure string }{
		{"legacy", "The CLI must support ACP v2 with sessions or ACP v1 with session resume or load. Update the CLI or its ACP adapter."},
		{"busy", "The CLI session is not idle yet."},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			t.Parallel()
			// Given a v1 CLI without resume or a saved session that requires action.
			a, binding := newACPFixture(t)
			if err := os.WriteFile(filepath.Join(binding.Cwd, tc.marker), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.marker == "busy" {
				binding.ExternalID = "fixture-session"
				if err := os.WriteFile(filepath.Join(binding.Cwd, "saved-session"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// When the owner sends input, the CLI must not see a prompt.
			answer, failure := runACPFixture(t, a, &binding, "blocked")
			if answer != "" || failure != tc.failure || binding.CreationStarted {
				t.Fatalf("answer=%q, failure=%q, binding=%+v", answer, failure, binding)
			}
			if _, err := os.Stat(filepath.Join(binding.Cwd, "prompted")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected prompt: %v", err)
			}
		})
	}
}

func TestUserCannotPromptAcpWhenTheNewSessionIsBusy(t *testing.T) {
	t.Parallel()
	// Given a CLI that reports running after it answers session/new.
	a, binding := newACPFixture(t)
	if err := os.WriteFile(filepath.Join(binding.Cwd, "new-busy"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// When the owner sends the first input, Dex binds the CLI session without prompting it.
	answer, failure := runACPFixture(t, a, &binding, "blocked")
	if answer != "" || failure != "The CLI session is not idle yet." || binding.ExternalID != "fixture-session" {
		t.Fatalf("answer=%q, failure=%q, session=%q", answer, failure, binding.ExternalID)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "prompted")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected prompt: %v", err)
	}
}

func TestUserGetsNewAcpSessionOptionsFromResume(t *testing.T) {
	t.Parallel()
	// Given a CLI that switches to the selected model between creation and resume.
	a, binding := newACPFixture(t)
	binding.ModelID = "two"
	if err := os.WriteFile(filepath.Join(binding.Cwd, "resume-options"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Then Dex uses the current selection without asking the CLI to set it again.
	answer, failure := runACPFixture(t, a, &binding, "first")
	if answer != "fixture answer" || failure != "" {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
}

func TestUserDoesNotPromptWhenTheNewAcpSessionCannotResume(t *testing.T) {
	t.Parallel()
	// Given a CLI that creates a session but rejects resume.
	a, binding := newACPFixture(t)
	if err := os.WriteFile(filepath.Join(binding.Cwd, "new-resume-failure"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Then Dex reports that no prompt was sent and gives the CLI time to save.
	answer, failure := runACPFixture(t, a, &binding, "first")
	if answer != "" || failure != "The CLI could not resume the new ACP session. No prompt was sent." || binding.ExternalID != "fixture-session" {
		t.Fatalf("answer=%q, failure=%q, session=%q", answer, failure, binding.ExternalID)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "saved-session")); err != nil {
		t.Fatalf("CLI did not save on EOF: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "prompted")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected prompt: %v", err)
	}
}

func TestUserSeesOnlyNewTextInAcpWholeMessageUpdates(t *testing.T) {
	t.Parallel()
	// Given whole updates for an answer and a thought with the same ID.
	a, binding := newACPFixture(t)
	var text, thinking []string
	// When the CLI repeats the answer and then extends it.
	answer, failure := runACPFixtureStream(t.Context(), a, &binding, "upsert", AcpStream{
		OnText:     func(delta string) { text = append(text, delta) },
		OnThinking: func(delta string) { thinking = append(thinking, delta) },
	})
	// Then the stream shows each prefix once and keeps the thought separate.
	if answer != "fixture answer" || failure != "" || !slices.Equal(text, []string{"fixture", " answer"}) || !slices.Equal(thinking, []string{"Thinking"}) {
		t.Fatalf("answer=%q, failure=%q, text=%q, thinking=%q", answer, failure, text, thinking)
	}
}

func TestUserKeepsAcpToolOutputUntilContentIsCleared(t *testing.T) {
	t.Parallel()
	// Given a CLI that reports tool output and then patches the same tool.
	a, binding := newACPFixture(t)
	var output string
	var shown []string
	// When the CLI omits content and then clears it with null or an empty list.
	answer, failure := runACPFixtureStream(t.Context(), a, &binding, "tool-content-patch", AcpStream{
		OnTool: func(update AcpToolUpdate) {
			if update.Output != nil {
				output = *update.Output
			}
			shown = append(shown, output)
		},
	})
	// Then omission preserves output, and both explicit clears retain any raw output in the same update.
	if answer != "fixture answer" || failure != "" || !slices.Equal(shown, []string{"working", "working", "working", "", "again", "", "exit status 1", "exit status 2", "chunk", "exit status 2"}) {
		t.Fatalf("answer=%q, failure=%q, tool output=%q", answer, failure, shown)
	}
}

func TestUserSeesAcpToolDiffPathsAndJoinedText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		prompt string
		output []string
	}{
		{"tool-diff", []string{"Diff: old.txt -> new.txt\nDiff: other.txt"}},
		{"tool-join", []string{"/tmp/pro", "/tmp/project", "/tmp/project\ndone"}},
		// The output of a terminal arrives in separate updates and replaces the terminal ID.
		{"tool-terminal", []string{"", "line1\n", "line1\nline2\n"}},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()
			// Given a CLI that reports a diff without a patch or splits a tool's text.
			a, binding := newACPFixture(t)
			var output []string
			// When the prompt runs, Dex renders paths and joins adjacent text.
			answer, failure := runACPFixtureStream(t.Context(), a, &binding, tc.prompt, AcpStream{
				OnTool: func(update AcpToolUpdate) {
					if update.Output != nil {
						output = append(output, *update.Output)
					}
				},
			})
			if answer != "fixture answer" || failure != "" || !slices.Equal(output, tc.output) {
				t.Fatalf("answer=%q, failure=%q, tool output=%q; want %q", answer, failure, output, tc.output)
			}
		})
	}
}

func TestAcpPromptHandlesLargeUpdateAndNoisyStdout(t *testing.T) {
	t.Parallel()
	// Given a CLI that logs to stdout and reports a 1.7 MB diff.
	a, binding := newACPFixture(t)
	// When a prompt returns that diff before the answer text.
	answer, failure := runACPFixture(t, a, &binding, "large")
	// Then only the text chunk reaches the caller.
	if answer != "fixture answer" || failure != "" {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
}

func TestUserStopsAcpV1WithoutGrantingPermission(t *testing.T) {
	t.Parallel()
	a, binding := newACPFixture(t)
	if err := os.WriteFile(filepath.Join(binding.Cwd, "v1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	binding.AutoApprove = true
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	// When Stop happens during the prompt, the CLI must see cancel and finish.
	_, failure := runACPFixtureStream(ctx, a, &binding, "stop-v1", AcpStream{OnText: func(string) { stop() }})
	if failure != `The ACP turn ended with stop reason "cancelled".` {
		t.Fatalf("expected a v1 terminal response, got %q", failure)
	}
	// The permission request during Stop was not auto-approved.
	if _, err := os.Stat(filepath.Join(binding.Cwd, "cancelled")); err != nil {
		t.Fatal(err)
	}
}

func TestUserGetsAnAcpIdleFailureWhenCliStdinIsBlocked(t *testing.T) {
	t.Parallel()
	a, binding := newACPFixture(t)
	binding.AutoApprove = true
	a.config.AcpTimeout = time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// A CLI that stops reading can block Dex's write before the idle timer fires.
	start := time.Now()
	_, failure := runACPFixtureStream(ctx, a, &binding, "blocked-stdin", AcpStream{})
	if failure != acpIdleLimitMessage || time.Since(start) > 7*time.Second {
		t.Fatalf("expected a bounded idle failure, got %q after %s", failure, time.Since(start))
	}
	if binding.ProcessGroup != 0 {
		t.Fatalf("blocked process group is still recorded: %d", binding.ProcessGroup)
	}
}

func TestAcpPromptDeclinesPermissionAndContinues(t *testing.T) {
	t.Parallel()
	// Given a CLI that checks Dex's permission response.
	a, binding := newACPFixture(t)
	// When the CLI requests approval mid-turn and no Owner can answer.
	answer, failure := runACPFixture(t, a, &binding, "permission")
	// Then Dex declines this tool call, and the CLI finishes the turn.
	if answer != "fixture answer" || failure != "" {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "cancelled")); err != nil {
		t.Fatal(err)
	}
}

func TestUserControlsAcpOneTimePermissions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prompt  string
		enabled bool
		option  string
	}{
		{name: "off", prompt: "allow-once", option: "decline"},
		{name: "on", prompt: "allow-once", enabled: true, option: "first-grant"},
		{name: "no one-time option", prompt: "no-allow-once", enabled: true, option: "decline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, binding := newACPFixture(t)
			binding.AutoApprove = tc.enabled
			answer, failure := runACPFixture(t, a, &binding, tc.prompt)
			if answer != "fixture answer" || failure != "" {
				t.Fatalf("answer=%q, failure=%q", answer, failure)
			}
			if _, err := os.Stat(filepath.Join(binding.Cwd, tc.option)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUserCanPromptAcpAgainWhileThePreviousGroupIsBeingReaped(t *testing.T) {
	t.Parallel()
	// Given a CLI that leaves a group member behind as it exits.
	a, binding := newACPFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	var reaped chan struct{}
	defer func() {
		cancel()
		if reaped != nil {
			<-reaped
		}
	}()
	answer, failure := runACPFixtureStream(ctx, a, &binding, "first", AcpStream{
		OnText: func(string) {
			// The test owns the child so it can reproduce a slow reaper without relying on PID 1.
			group := binding.ProcessGroup
			child := exec.CommandContext(ctx, "/bin/sleep", "0.3")
			child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: group}
			if err := child.Start(); err != nil {
				t.Error(err)
				return
			}
			reaped = make(chan struct{})
			go func() {
				defer close(reaped)
				defer func() { _ = child.Wait() }()
				poll := time.NewTicker(10 * time.Millisecond)
				defer poll.Stop()
				for !errors.Is(syscall.Kill(group, 0), syscall.ESRCH) {
					select {
					case <-ctx.Done():
						return
					case <-poll.C:
					}
				}
				// Delay reaping after the CLI leader exits, as a slow host reaper would.
				select {
				case <-ctx.Done():
				case <-time.After(300 * time.Millisecond):
				}
			}()
		},
	})
	if reaped == nil || answer != "fixture answer" || failure != "" {
		t.Fatalf("first turn: answer=%q, failure=%q, child started=%t", answer, failure, reaped != nil)
	}

	// When the owner sends another prompt immediately, the original session resumes.
	answer, failure = runACPFixtureStream(ctx, a, &binding, "second", AcpStream{})
	if answer != "fixture answer" || failure != "" || binding.ProcessGroup != 0 {
		t.Fatalf("second turn: answer=%q, failure=%q, group=%d", answer, failure, binding.ProcessGroup)
	}
}

func TestAcpPromptProcessGroupGuard(t *testing.T) {
	t.Parallel()
	// Given a saved process group whose leader is still alive.
	a, binding := newACPFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `read -r ping && printf '%s\n' "$ping"`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	binding.ProcessGroup = cmd.Process.Pid
	// When Dex tries to prompt the same session.
	answer, failure := runACPFixture(t, a, &binding, "blocked")
	// Then Dex blocks the prompt and does not signal or clear the saved group.
	if answer != "" || !strings.Contains(failure, "has not exited") || binding.ProcessGroup != cmd.Process.Pid {
		t.Fatalf("answer=%q, failure=%q, group=%d", answer, failure, binding.ProcessGroup)
	}
	if _, err := fmt.Fprintln(stdin, "alive"); err != nil {
		t.Fatal(err)
	}
	if got, err := bufio.NewReader(stdout).ReadString('\n'); got != "alive\n" || err != nil {
		t.Fatalf("saved process did not reply: %q, %v", got, err)
	}
}

func TestAcpProjectionThroughBots(t *testing.T) {
	t.Parallel()
	// Given a local ACP provider and an available non-ACP fallback.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	started, release := make(chan Ref, 1), make(chan struct{})
	a := coreEngine(t, Config{
		FallbackModel: func(context.Context, string) ModelRef { return coreOptions("echo").Model },
		AcpTurn: func(ctx context.Context, request AcpRequest, stream AcpStream) (string, string) {
			ref, requestID := request.Ref, request.RequestID
			wait := func() bool {
				select {
				case <-release:
					return ctx.Err() == nil
				case <-ctx.Done():
					return false
				}
			}
			switch requestID {
			case "first":
				started <- ref
				stream.OnThinking("Check ")
				if !wait() {
					return "", "Fixture cancelled."
				}
				stream.OnThinking("files")
				stream.OnTool(AcpToolUpdate{ID: "call", Title: "Read notes", Kind: "read", Status: "in_progress", Input: map[string]any{"path": "notes"}})
				stream.OnText("ACP: ")
				if !wait() {
					return "", "Fixture cancelled."
				}
				stream.OnTool(AcpToolUpdate{ID: "call", Status: "completed", Output: new("notes found")})
				stream.OnText("first")
				if !wait() {
					return "", "Fixture cancelled."
				}
			case "failure":
				return "", AcpUnknownOutcome
			}
			return "ACP: " + requestID, ""
		},
	})
	_, err := a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "fixture", API: "acp", Command: "fixture-cli", Models: []string{"default"}}})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{ACP: true, Model: ModelRef{Provider: "fixture", ModelID: "default"}}
	ref := coreCreate(t, a, "alpha", options)
	watch, err := a.Watch(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	defer close(release)
	advance := func() {
		select {
		case release <- struct{}{}:
		case <-ctx.Done():
			t.Fatal("ACP turn did not reach the gate")
		}
	}
	items := watch.Snapshot.Items
	await := func(kind, value string) Item {
		for {
			for _, item := range items {
				if item.Kind == kind && (item.Text == value || item.Status == value) {
					if item.EntryID != 0 {
						t.Fatalf("%s was committed before the gate opened: %+v", kind, item)
					}
					return item
				}
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no live %s %q: %+v", kind, value, items)
			case event, ok := <-watch.Events:
				if !ok {
					t.Fatal("the ACP watch closed")
				}
				switch event.Type {
				case "snapshot":
					items = event.Items
				case "item":
					if i := slices.IndexFunc(items, func(it Item) bool { return it.ID == event.Item.ID }); i >= 0 {
						items[i] = *event.Item
					} else {
						items = append(items, *event.Item)
					}
				case "append":
					if i := slices.IndexFunc(items, func(it Item) bool { return it.ID == event.ID }); i >= 0 {
						items[i].Text += event.Text
					}
				}
			}
		}
	}
	submit := func(id string) (*Submission, error) {
		return a.Submit(ctx, ref, Input{Options: options, Kind: "message", RequestID: id, Content: "native transcript", Origin: "web"})
	}
	first, err := submit("first")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-started:
		if got != ref {
			t.Fatalf("ACP turn ref=%+v, want %+v", got, ref)
		}
	case <-ctx.Done():
		t.Fatal("ACP turn did not start")
	}
	// When two follow-ups arrive while the first turn is active.
	second, err := submit("second")
	if err != nil {
		t.Fatal(err)
	}
	// Then only one follow-up fits, and each first-party answer comes from ACP.
	if _, err := submit("third"); !errors.Is(err, ErrAcpQueueFull) {
		t.Fatalf("second follow-up: %v", err)
	}
	// The watch sees each stage while the fixture still holds the turn open.
	await("thinking", "Check ")
	advance()
	await("thinking", "Check files")
	running := await("tool", "running")
	await("assistant", "ACP: ")
	advance()
	done := await("tool", "done")
	if done.ID != running.ID || done.Output != "notes found" || done.Args["path"] != "notes" {
		t.Fatalf("the ACP update did not complete the same tool: %+v, %+v", running, done)
	}
	await("assistant", "ACP: first")
	advance()
	for _, want := range []struct {
		s      *Submission
		answer string
	}{{first, "ACP: first"}, {second, "ACP: second"}} {
		if got := coreWait(t, want.s); got.Status != "done" || got.Answer != want.answer {
			t.Fatalf("outcome: %+v; want %q", got, want.answer)
		}
	}
	history, err := a.History(ctx, ref, math.MaxInt64, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(history.Items, func(item Item) bool {
		return item.ID == done.ID && item.Kind == "tool" && item.Status == "done" && item.Output == done.Output
	}) || !slices.ContainsFunc(history.Items, func(item Item) bool {
		return item.Kind == "thinking" && item.Text == "Check files"
	}) || !slices.ContainsFunc(history.Items, func(item Item) bool {
		return item.Kind == "assistant" && item.Text == "ACP: first"
	}) {
		t.Fatalf("ACP history: %+v", history.Items)
	}
	failed, err := submit("failure")
	if err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, failed); got.Status != "unanswered" || got.Answer != "" {
		t.Fatalf("ACP failure reached the fallback: %+v", got)
	}
}
