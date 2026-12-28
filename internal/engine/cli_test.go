package engine

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func fixtureCLIHooks(binding *CLIBinding) CLITurnHooks {
	return CLITurnHooks{
		SetExternalID: func(_ context.Context, id string) error {
			if binding.ExternalID != "" {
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
		{ID: "dex", Name: "mcp__dex__call_tool",
			Input: map[string]any{"name": "session_new", "arguments": map[string]any{"message": "Child work"}}},
		{ID: "legacy", Name: "mcp__dex__session_new"},
		{ID: "agy", Name: "MCP Tool call_tool", Input: map[string]any{"ServerName": "dex", "ToolName": "call_tool",
			"Arguments": map[string]any{"name": "session_new", "arguments": map[string]any{"message": "Agy work"}}}},
		{ID: "agy-call-mcp-codemode", Name: "call_mcp_tool",
			Input: map[string]any{"ServerName": "dex", "ToolName": "codemode", "Arguments": map[string]any{"code": "return 1;"}}},
		{ID: "agy-bracket-codemode", Name: "[MCP Tool] codemode",
			Input: map[string]any{"ServerName": "dex", "ToolName": "codemode", "Arguments": map[string]any{"code": "return 2;"}}},
		{ID: "agy-default-api-runner", Name: "default_api:call_mcp_tool",
			Input: map[string]any{"ServerName": "dex", "ToolName": "runner_read", "Arguments": map[string]any{"runnerId": "r1", "path": "README.md"}}},
		{ID: "agy-call-tool-external", Name: "MCP Tool call_tool",
			Input: map[string]any{"ServerName": "dex", "ToolName": "call_tool",
				"Arguments": map[string]any{"name": "mcp__gmail__list_messages", "arguments": map[string]any{"q": "from:alice"}}}},
		{ID: "agy-no-args", Name: "call_mcp_tool",
			Input: map[string]any{"ServerName": "dex", "ToolName": "runner_list"}},
		{ID: "agy-nil-args", Name: "call_mcp_tool",
			Input: map[string]any{"ServerName": "dex", "ToolName": "runner_list", "Arguments": nil}},
		{ID: "agy-gmail", Name: "call_mcp_tool",
			Input: map[string]any{"ServerName": "gmail", "ToolName": "list_messages", "Arguments": map[string]any{"q": "hi"}}},
		{ID: "agy-other", Name: "MCP Tool session_new", Input: map[string]any{"ServerName": "notes", "ToolName": "session_new"}},
		{ID: "bash-input", Name: "Bash", Input: map[string]any{"ServerName": "dex", "ToolName": "session_new"}},
		{ID: "other", Name: "mcp__notes__session_new"},
	} {
		response.tool(1, update)
		// When the call ends, its update has no name.
		response.tool(1, CLIToolUpdate{ID: update.ID, Status: "completed", Output: new(`{"id":"7"}`)})
	}
	response.finish("")
	// Pre-OAR transcripts can also have a title and kind.
	response.msg.Content = append(response.msg.Content, ai.ToolCall{ID: "bash", Namespace: cliToolNamespace,
		Arguments: ai.JSONObject{"name": "Bash", "title": "mcp__dex__session_new", "kind": "execute"}})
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
		"call_mcp_tool|other",
		"MCP Tool session_new|other",
		"Bash|other",
		"mcp__notes__session_new|other",
		"mcp__dex__session_new|execute",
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
				stream.OnTool(CLIToolUpdate{ID: "call", Name: "Read notes", Status: "in_progress", Input: map[string]any{"path": "notes"}})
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
			case "output-only":
				stream.OnUsage(ai.Usage{Output: 3})
				return "CLI: " + requestID, ""
			}
			stream.OnUsage(ai.Usage{Input: 7, Output: 3, CacheRead: 11, CacheWrite: 2})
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
		return item.Kind == "assistant" && item.Text == "CLI: first" && item.Usage != nil &&
			item.Usage.CacheRead == 11 && item.Usage.CacheWrite == 2 && item.Usage.ContextTokens == 0
	}) {
		t.Fatalf("CLI history: %+v", history.Items)
	}
	report, err := a.SessionContext(ctx, ref, options, &CLIUsage{Used: 200, Size: 1000})
	if err != nil || !report.Estimated || report.Tokens != 200 || report.ContextWindow != 1000 ||
		report.SessionTotals.Turns != 2 || report.SessionTotals.Input != 14 || report.SessionTotals.Output != 6 ||
		report.SessionTotals.CacheRead != 22 || report.SessionTotals.CacheWrite != 4 ||
		report.LatestTurn == nil || report.LatestTurn.CacheHitRate == nil || *report.LatestTurn.CacheHitRate != 0.55 ||
		categoryTokens(report.Categories) != report.Tokens || report.Categories[0].Name != "System & runtime" ||
		report.Categories[0].Tokens <= 0 || report.Categories[3].Tokens <= 0 {
		t.Fatalf("CLI context: %+v, latest: %+v, err: %v", report, report.LatestTurn, err)
	}
	if err := a.RecordCLICompaction(ctx, ref, "compact"); err != nil {
		t.Fatal(err)
	}
	report, err = a.SessionContext(ctx, ref, options, nil)
	if err != nil || report.Tokens != 0 || report.SessionTotals.Compactions != 1 ||
		report.SessionTotals.Turns != 2 || report.SessionTotals.CacheRead != 22 {
		t.Fatalf("CLI compacted context: %+v, err: %v", report, err)
	}
	if err := a.Reset(ctx, ref, "reset", ""); err != nil {
		t.Fatal(err)
	}
	report, err = a.SessionContext(ctx, ref, options, &CLIUsage{Used: 200, Size: 1000})
	if err != nil || report.Tokens != 0 || report.ContextWindow != 1000 ||
		report.SessionTotals.Turns != 2 || report.SessionTotals.Compactions != 1 || report.SessionTotals.CacheRead != 22 {
		t.Errorf("CLI reset with saved usage: %+v, err: %v", report, err)
	}
	outputOnly, err := submit("output-only")
	if err != nil {
		t.Fatal(err)
	}
	coreWait(t, outputOnly)
	report, err = a.SessionContext(ctx, ref, options, &CLIUsage{Used: 50, Size: 1000})
	if err != nil || report.Tokens != 50 || report.ContextWindow != 1000 ||
		report.LatestTurn == nil || report.LatestTurn.Output != 3 || report.LatestTurn.CacheHitRate != nil ||
		report.SessionTotals.Turns != 3 || report.SessionTotals.CacheHitRate == nil || *report.SessionTotals.CacheHitRate != 0.55 {
		t.Fatalf("output-only turn: %+v, latest: %+v, err: %v", report, report.LatestTurn, err)
	}
	failed, err := submit("failure")
	if err != nil {
		t.Fatal(err)
	}
	if got := coreWait(t, failed); got.Status != "unanswered" || got.Answer != "" {
		t.Fatalf("CLI failure reached the fallback: %+v", got)
	}
}

func TestUserGetsConfirmedAnswerAfterCLIProviderRemoval(t *testing.T) {
	t.Parallel()
	// Given a queued input with a confirmed answer when the provider disappears.
	ctx := t.Context()
	started, release := make(chan struct{}), make(chan struct{})
	a := coreEngine(t, Config{CLITurn: func(ctx context.Context, r CLIRequest, _ CLIStream) (string, string) {
		if r.RequestID == "active" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", "cancelled"
			}
		}
		if r.RequestID == "queued" && r.Target != nil {
			t.Error("removed provider still executable")
		}
		return "saved " + r.RequestID, ""
	}})
	if _, err := a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "saved", API: "oar", Command: "dex-oar", Args: "demo", Models: []string{"m"}}}); err != nil {
		t.Fatal(err)
	}
	opts := Options{CLI: true, Model: ModelRef{Provider: "saved", ModelID: "m"}}
	ref := coreCreate(t, a, "alpha", opts)
	submit := func(id string) *Submission {
		s, err := a.Submit(ctx, ref, Input{Options: opts, Kind: "message", RequestID: id, Content: "prompt", Origin: "web"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := submit("active")
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("turn never started")
	}
	second := submit("queued")
	// When the next generation starts without its provider.
	_, err := a.Catalog.ConfigureAsync(ctx, nil)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	coreWait(t, first)
	// Then recovery can return the receipt without dispatching to a model.
	if got := coreWait(t, second); got.Answer != "saved queued" {
		t.Fatalf("missing confirmed answer: %+v", got)
	}
}

func TestUserCLIReplySurvivesColdRecovery(t *testing.T) {
	t.Parallel()
	// Given a CLI that streams progress before an optional final answer.
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), Home: t.TempDir(), CLITurn: func(_ context.Context, r CLIRequest, s CLIStream) (string, string) {
		s.OnText("Working")
		reply := ""
		if r.RequestID == "complete" {
			reply = "Done"
		}
		s.OnText(reply)
		return reply, ""
	}}
	a := coreEngine(t, cfg)
	if _, err := a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "fixture", API: "oar", Args: "demo", Command: "fixture-cli", Models: []string{"default"}}}); err != nil {
		t.Fatal(err)
	}
	opts := Options{CLI: true, Model: ModelRef{Provider: "fixture", ModelID: "default"}}
	ref := coreCreate(t, a, "alpha", opts)
	// When the engine settles both turns and closes.
	saved := map[string]Outcome{}
	for id, reply := range map[string]string{"complete": "Done", "silent": ""} {
		sub, err := a.Submit(ctx, ref, Input{Options: opts, Kind: "message", RequestID: id, Content: "prompt", Origin: "web"})
		if err != nil {
			t.Fatal(err)
		}
		got := coreWait(t, sub)
		if got.Answer != "Working"+reply || got.Reply == nil || *got.Reply != reply {
			t.Fatalf("%s: %+v", id, got)
		}
		saved[id] = got
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	// Then recovery retains both the transcript text and the explicit reply.
	cold := coreEngine(t, cfg)
	for id, want := range saved {
		got, err := cold.RecoveryOutcome(ctx, ref, id)
		if err != nil || got.State != RecoverySettled || !got.Outcome.Equal(want) {
			t.Fatalf("%s: %+v, %v", id, got, err)
		}
	}
}
