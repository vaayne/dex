package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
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
)

const acpFixture = `#!/bin/sh
set -eu
[ "$*" = acp ]
[ "${DEX_FIXTURE_SECRET-unset}" = unset ]
[ "$PATH" = /usr/bin:/bin ]
reply() { printf '%s\n' "$1"; }
while IFS= read -r request; do
  case "$request" in
    *'"method":"initialize"'*)
      reply 'CLI startup notice'
      reply ''
      reply '{"jsonrpc":"1.0"}'
      reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}' ;;
    *'"method":"session/new"'*)
      [ ! -e saved-session ]
      reply '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture-session","configOptions":[{"id":"model","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}}' ;;
    *'"method":"session/set_config_option"'*'"value":"two"'*)
      reply '{"jsonrpc":"2.0","id":3,"error":{"code":-32602,"message":"fixture rejected the selection"}}' ;;
    *'"method":"session/load"'*'"sessionId":"fixture-session"'*)
      [ -e saved-session ]
      reply '{"jsonrpc":"2.0","id":2,"result":{}}' ;;
    *'"method":"session/prompt"'*)
      case "$request" in
        *'"text":"permission"'*)
          reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{}}'
          IFS= read -r denial
          case "$denial" in
            *'"id":"permission"'*'"outcome":{"outcome":"cancelled"}'*) : > cancelled ;;
            *) exit 1 ;;
          esac ;;
        *'"text":"large"'*)
          printf '%s' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"tool_call_update","diff":"'
          /usr/bin/head -c 1700000 /dev/zero | /usr/bin/tr '\000' x
          reply '"}}}'
          reply 'CLI progress notice' ;;
      esac
      reply '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"fixture answer"}}}}'
      reply '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}' ;;
    *) exit 1 ;;
  esac
done
: > saved-session
`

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
	binding.ProviderID = "fixture"
	binding.Command = program
	return a, binding
}

func runACPFixture(t *testing.T, a *Bots, binding *AcpBinding, text string) (answer, failure string) {
	t.Helper()
	answer, failure = a.PromptAcp(t.Context(), *binding, text, AcpStream{}, func(_ context.Context, old, next int) error {
		if binding.ProcessGroup != old {
			return fmt.Errorf("process group is %d, expected %d", binding.ProcessGroup, old)
		}
		binding.ProcessGroup = next
		return nil
	}, func(context.Context) error {
		if binding.CreationStarted {
			return errors.New("session creation was already started")
		}
		binding.CreationStarted = true
		return nil
	}, func(_ context.Context, id string) error {
		if !binding.CreationStarted || binding.ExternalID != "" {
			return errors.New("unexpected session confirmation")
		}
		binding.ExternalID = id
		return nil
	})
	return answer, failure
}

func TestAcpCatalogDiscoversSessionOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, response string
		ids, names     []string
		levels         []ai.ModelThinkingLevel
		modes          []ACPMode
	}{
		{
			name:     "config options",
			response: `{"sessionId":"discovery","configOptions":[{"id":"llm","category":"model","options":[{"group":"recommended","name":"Recommended","options":[{"value":"one","name":"Model One"},{"value":"two"}]}]},{"id":"thought_level","options":[{"value":"low"},{"value":"high"},{"value":"xhigh"},{"value":"unknown"}]},{"id":"mode","options":[{"value":"plan","name":"Plan","description":"Review changes"}]}],"models":{"availableModels":[{"modelId":"legacy"}]},"modes":{"availableModes":[{"id":"legacy","name":"Legacy"}]}}`,
			ids:      []string{"one", "two"}, names: []string{"Model One", "two"},
			levels: []ai.ModelThinkingLevel{ai.ThinkingLow, ai.ThinkingHigh, ai.ThinkingXHigh},
			modes:  []ACPMode{{ID: "plan", Name: "Plan", Description: "Review changes"}},
		},
		{
			name:     "legacy lists",
			response: `{"sessionId":"discovery","models":{"availableModels":[{"modelId":"legacy","name":"Legacy Model"}]},"modes":{"availableModes":[{"id":"normal","name":"Normal"}]}}`,
			ids:      []string{"legacy"}, names: []string{"Legacy Model"}, modes: []ACPMode{{ID: "normal", Name: "Normal"}},
		},
		{name: "no models", response: `{"sessionId":"discovery"}`, ids: []string{"default"}, names: []string{"Fixture CLI"}},
		{name: "cannot open session", ids: []string{"default"}, names: []string{"Fixture CLI"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a CLI with a specific discovery response.
			program := filepath.Join(t.TempDir(), "fixture-cli")
			script := `#!/bin/sh
set -eu
IFS= read -r request
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}'
IFS= read -r request
case "$request" in *'"method":"session/new"'*'dex-acp-probe-'*'"mcpServers":[]'*) ;; *) exit 1 ;; esac
`
			if tc.response != "" {
				script += "printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":" + tc.response + "}'\n"
			}
			if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			catalog := newCatalog(false, "")
			t.Cleanup(func() { _ = catalog.Close() })
			ctx := t.Context()
			// When the provider is registered and discovery finishes.
			op, err := catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "fixture", Name: "Fixture", API: "acp", Command: program}})
			if err != nil {
				t.Fatal(err)
			}
			if failures, err := op.Wait(ctx); err != nil || len(failures) != 0 {
				t.Fatalf("discovery: %v, %v", failures, err)
			}
			// Then the catalog shows the models, their exact thinking levels, and modes.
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
			if modes := catalog.ACPModes("fixture"); !slices.Equal(modes, tc.modes) {
				t.Fatalf("modes: %+v; want %+v", modes, tc.modes)
			}
		})
	}
}

func TestAcpPromptDoesNotRunAfterConfigRejection(t *testing.T) {
	t.Parallel()
	// Given a CLI that lists a model but rejects selecting it.
	a, binding := newACPFixture(t)
	binding.ModelID = "two"
	// When a prompt is requested for that model, no prompt reaches the CLI.
	answer, failure := runACPFixture(t, a, &binding, "permission")
	if answer != "" || failure != "ACP could not apply the selected model or mode." {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "cancelled")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected prompt: %v", err)
	}
	// Then the next prompt can load the saved session with valid settings.
	binding.ModelID = "one"
	answer, failure = runACPFixture(t, a, &binding, "retry")
	if answer != "fixture answer" || failure != "" {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
}

func TestAcpPromptCreatesAndLoadsSession(t *testing.T) {
	t.Parallel()
	// Given a project with no ACP session.
	a, binding := newACPFixture(t)
	// When two prompts run in separate CLI processes.
	for _, prompt := range []string{"first", "second"} {
		answer, failure := runACPFixture(t, a, &binding, prompt)
		// Then the CLI saves the first session on EOF and loads that ID for the second prompt.
		if answer != "fixture answer" || failure != "" || binding.ExternalID != "fixture-session" || binding.ProcessGroup != 0 {
			t.Fatalf("prompt %q: answer=%q, failure=%q, binding=%+v", prompt, answer, failure, binding)
		}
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

func TestAcpPromptDeniesPermission(t *testing.T) {
	t.Parallel()
	// Given a CLI that checks Dex's permission response.
	a, binding := newACPFixture(t)
	// When the CLI requests approval mid-turn.
	answer, failure := runACPFixture(t, a, &binding, "permission")
	// Then Dex sends cancelled and does not return a partial answer as success.
	if answer != "" || !strings.Contains(failure, "Dex denied") {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "cancelled")); err != nil {
		t.Fatal(err)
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
		AcpTurn: func(ctx context.Context, ref Ref, requestID string, stream AcpStream) (string, string) {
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
				stream.OnTool(AcpToolUpdate{ID: "call", Status: "completed", Output: "notes found"})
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
