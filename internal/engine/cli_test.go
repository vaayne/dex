package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

func runCLIFixture(t *testing.T, a *Bots, binding *CLIBinding, text string) (answer, failure string) {
	t.Helper()
	return runCLIFixtureStream(t.Context(), a, binding, text, CLIStream{})
}

func runCLIFixtureStream(ctx context.Context, a *Bots, binding *CLIBinding, text string, stream CLIStream) (answer, failure string) {
	return a.PromptCLI(ctx, *binding, CLIPrompt{Text: text, Handoff: func() string { return text }}, stream, fixtureCLIHooks(binding))
}

func fixtureCLIHooks(binding *CLIBinding) CLITurnHooks {
	created := binding.ExternalID != ""
	return CLITurnHooks{
		SetGroup: func(_ context.Context, old, next int) error {
			if binding.ProcessGroup != old {
				return fmt.Errorf("process group is %d, expected %d", binding.ProcessGroup, old)
			}
			binding.ProcessGroup = next
			return nil
		},
		ClaimCreation: func(context.Context) error {
			if created {
				return errors.New("session creation was already started")
			}
			created = true
			return nil
		},
		ConfirmCreation: func(_ context.Context, id string) error {
			if !created || binding.ExternalID != "" {
				return errors.New("unexpected session confirmation")
			}
			binding.ExternalID = id
			return nil
		},
		ReplaceSession: func(_ context.Context, id string) error {
			if binding.ExternalID != id {
				return errors.New("wrong session")
			}
			binding.ExternalID = ""
			created = false
			return nil
		},
		Revoke: func() {},
	}
}

func TestUserSeesDexToolsOfTheCLIUnderTheirDexNames(t *testing.T) {
	t.Parallel()
	// Given a CLI that calls a Dex tool, another MCP tool, and a command whose title imitates a Dex tool.
	response := newCLIResponse(nil)
	for _, update := range []CLIToolUpdate{
		{ID: "dex", Name: "mcp__dex__call_tool", Title: "dex: call_tool", Kind: "execute",
			Input: map[string]any{"name": "session_new", "arguments": map[string]any{"message": "Child work"}}},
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
		response.tool(1, CLIToolUpdate{ID: update.ID, Status: "completed", Output: new(`{"id":"7"}`)})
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
	response := newCLIResponse(nil)
	response.tool(1, CLIToolUpdate{ID: "channel", Name: "mcp__dex__call_tool", Status: "completed",
		Input: map[string]any{"name": "channel_update", "arguments": map[string]any{"token": "secret"}}})
	response.finish("")
	hide := func(name string) bool { return name == "channel_update" }
	// Then the card names the tool and shows no arguments.
	items := (projection{hideToolArguments: hide}).assistantItems(response.msg, "answer", nil, nil, false, true)
	if len(items) != 1 || items[0].Name != "channel_update" || items[0].Args != nil {
		t.Fatalf("hidden arguments shown: %+v", items)
	}
}

func TestCLIProjectionThroughBots(t *testing.T) {
	t.Parallel()
	// Given a local CLI provider and an available non-CLI fallback.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	started, release := make(chan Ref, 1), make(chan struct{})
	a := coreEngine(t, Config{
		FallbackModel: func(context.Context, string) ModelRef { return coreOptions("echo").Model },
		CLITurn: func(ctx context.Context, request CLIRequest, stream CLIStream) (string, string) {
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
				stream.OnTool(CLIToolUpdate{ID: "call", Title: "Read notes", Kind: "read", Status: "in_progress", Input: map[string]any{"path": "notes"}})
				stream.OnText("CLI: ")
				if !wait() {
					return "", "Fixture cancelled."
				}
				stream.OnTool(CLIToolUpdate{ID: "call", Status: "completed", Output: new("notes found")})
				stream.OnText("first")
				if !wait() {
					return "", "Fixture cancelled."
				}
			case "failure":
				return "", CLIUnknownOutcome
			}
			return "CLI: " + requestID, ""
		},
	})
	_, err := a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "fixture", API: "oar", Args: "demo", Command: "fixture-cli", Models: []string{"default"}}})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{CLI: true, Model: ModelRef{Provider: "fixture", ModelID: "default"}}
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
			t.Fatal("CLI turn did not reach the gate")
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
					t.Fatal("the CLI watch closed")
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
			t.Fatalf("CLI turn ref=%+v, want %+v", got, ref)
		}
	case <-ctx.Done():
		t.Fatal("CLI turn did not start")
	}
	// When two follow-ups arrive while the first turn is active.
	second, err := submit("second")
	if err != nil {
		t.Fatal(err)
	}
	// Then only one follow-up fits, and each first-party answer comes from CLI.
	if _, err := submit("third"); !errors.Is(err, ErrCLIQueueFull) {
		t.Fatalf("second follow-up: %v", err)
	}
	// The watch sees each stage while the fixture still holds the turn open.
	await("thinking", "Check ")
	advance()
	await("thinking", "Check files")
	running := await("tool", "running")
	await("assistant", "CLI: ")
	advance()
	done := await("tool", "done")
	if done.ID != running.ID || done.Output != "notes found" || done.Args["path"] != "notes" {
		t.Fatalf("the CLI update did not complete the same tool: %+v, %+v", running, done)
	}
	await("assistant", "CLI: first")
	advance()
	for _, want := range []struct {
		s      *Submission
		answer string
	}{{first, "CLI: first"}, {second, "CLI: second"}} {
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
		return item.Kind == "assistant" && item.Text == "CLI: first"
	}) {
		t.Fatalf("CLI history: %+v", history.Items)
	}
	failed, err := submit("failure")
	if err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, failed); got.Status != "unanswered" || got.Answer != "" {
		t.Fatalf("CLI failure reached the fallback: %+v", got)
	}
}
