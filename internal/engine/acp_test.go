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
update() { printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":%s}}\n' "$1"; }
response() { printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$request_id" "$1"; }
ack() { response '"result":{"messageId":"user"}'; }
permission() {
  reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{}}'
  IFS= read -r denial
  case "$denial" in
    *'"id":"permission"'*'"outcome":{"outcome":"cancelled"}'*) : > cancelled ;;
    *) exit 1 ;;
  esac
}
created=
while IFS= read -r request; do
  request_id=${request#*'"id":'}
  request_id=${request_id%%,*}
  case "$request" in
    *'"method":"initialize"'*)
      reply 'CLI startup notice'
      reply ''
      reply '{"jsonrpc":"1.0"}'
      if [ -e legacy ]; then
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}'
      else
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}}}}'
      fi ;;
    *'"method":"session/new"'*)
      [ ! -e saved-session ]
      created=yes
      reply '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture-session","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}}'
      if [ -e new-busy ]; then
        update '{"sessionUpdate":"state_update","state":"running"}'
      fi ;;
    *'"method":"session/set_config_option"'*'"type":"id"'*'"value":"two"'*)
      if [ -e config-busy ]; then
        : > configured
        update '{"sessionUpdate":"state_update","state":"running"}'
        response '"result":{}'
      else
        response '"error":{"code":-32602,"message":"fixture rejected the selection"}'
      fi ;;
    *'"method":"session/resume"'*'"sessionId":"fixture-session"'*)
      case "$request" in *'"replayFrom"'*) exit 1 ;; esac
      if [ -n "$created" ]; then
        if [ -e new-resume-failure ]; then
          response '"error":{"code":-32002,"message":"fixture rejected resume"}'
          continue
        fi
        if [ -e new-busy ]; then
          update '{"sessionUpdate":"state_update","state":"running"}'
        else
          update '{"sessionUpdate":"state_update","state":"idle"}'
        fi
        if [ -e resume-options ]; then
          response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"two","options":[{"value":"one"},{"value":"two"}]}]}'
        else
          response '"result":{}'
        fi
      else
        [ -e saved-session ]
        if [ -e busy ]; then
          update '{"sessionUpdate":"state_update","state":"requires_action"}'
        else
          update '{"sessionUpdate":"state_update","state":"idle"}'
        fi
        response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}'
      fi ;;
    *'"method":"session/prompt"'*)
      : > prompted
      case "$request" in
        *'"text":"snapshot"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
        *'"text":"rejected"'*)
          response '"error":{"code":-32602,"message":"private rejection detail"}'
          continue ;;
        *'"text":"rejected-no-code"'*)
          response '"error":{"message":"private rejection detail"}'
          continue ;;
        *'"text":"rejected-string-code"'*)
          response '"error":{"code":"bad","message":"private rejection detail"}'
          continue ;;
        *'"text":"rejected-null"'*)
          response '"error":null'
          continue ;;
        *'"text":"rejected-with-result"'*)
          response '"error":{"code":-32602,"message":"private rejection detail"},"result":null'
          continue ;;
        *'"text":"rejected-no-message"'*)
          response '"error":{"code":-32602}'
          continue ;;
        *'"text":"rejected-null-message"'*)
          response '"error":{"code":-32602,"message":null}'
          continue ;;
        *'"text":"rejected-number-message"'*)
          response '"error":{"code":-32602,"message":42}'
          continue ;;
      esac
      case "$request" in *'"text":"late"'*|*'"text":"late-permission"'*) ;; *'"text":"missing-id"'*) response '"result":{}' ;; *) ack ;; esac
      update '{"sessionUpdate":"state_update","state":"running"}'
      case "$request" in
        *'"text":"duplicate-error"'*)
          response '"error":{"code":-32602,"message":"duplicate response"}' ;;
        *'"text":"tool-content-patch"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"working"}}],"rawOutput":"hidden"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","rawOutput":null}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","title":"Retitled"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","status":"completed","content":null}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"again"}}]}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[]}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":null,"rawOutput":"exit status 1"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[],"rawOutput":"exit status 2"}'
          update '{"sessionUpdate":"tool_call_content_chunk","toolCallId":"patch","content":{"type":"content","content":{"type":"text","text":"chunk"}}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[]}' ;;
        *'"text":"tool-diff"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"diff","path":"legacy.txt"},{"type":"diff","changes":[{"path":"new.txt","oldPath":"old.txt"},{"path":"other.txt"}]}]}' ;;
        *'"text":"tool-join"'*)
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"/tmp/pro"}}]}'
          update '{"sessionUpdate":"tool_call_content_chunk","toolCallId":"patch","content":{"type":"content","content":{"type":"text","text":"ject"}}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","content":[{"type":"content","content":{"type":"text","text":"/tmp/pro"}},{"type":"content","content":{"type":"text","text":"ject"}},{"type":"terminal","terminalId":"build"},{"type":"content","content":{"type":"text","text":"done"}}]}' ;;
        *'"text":"permission"'*)
          permission
          continue ;;
        *'"text":"large"'*)
          printf '%s' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"tool_call_update","diff":"'
          /usr/bin/head -c 1700000 /dev/zero | /usr/bin/tr '\000' x
          reply '"}}}'
          reply 'CLI progress notice' ;;
      esac
      case "$request" in
        *'"text":"upsert"'*)
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"fixture"}]}'
          update '{"sessionUpdate":"agent_thought","messageId":"answer","content":[{"type":"text","text":"Thinking"}]}'
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"fixture"}]}'
          update '{"sessionUpdate":"agent_message","messageId":"answer","content":[{"type":"text","text":"fixture answer"}]}' ;;
        *) update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"fixture answer"}}' ;;
      esac
      case "$request" in
        *'"text":"no-end"'*)
          reply '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other-session","update":{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}}}' ;;
        *'"text":"unknown-then-idle"'*)
          update '{"sessionUpdate":"state_update","state":"unknown"}'
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'
          exit 0 ;;
        *'"text":"max-tokens"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"max_tokens"}' ;;
        *'"text":"null-stop"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":null}' ;;
        *) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
      esac
      case "$request" in
        *'"text":"late-permission"'*) permission; ack ;;
        *'"text":"late"'*) ack ;;
      esac ;;
    *) exit 1 ;;
  esac
done
if [ -e config-busy ]; then
  # Model a CLI that takes time to save after stdin reaches EOF.
  /bin/sleep 0.05
  : > saved-on-eof
fi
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
	return runACPFixtureStream(t.Context(), a, binding, text, AcpStream{})
}

func runACPFixtureStream(ctx context.Context, a *Bots, binding *AcpBinding, text string, stream AcpStream) (answer, failure string) {
	answer, failure = a.PromptAcp(ctx, *binding, text, stream, func(_ context.Context, old, next int) error {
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
			response: `{"sessionId":"discovery","configOptions":[{"configId":"mode","category":"other","type":"select","options":[{"value":"wrong"}]},{"configId":"model","type":"select","options":[{"value":"fallback"}]},{"configId":"llm","category":"model","type":"select","options":[{"groupId":"recommended","name":"Recommended","options":[{"value":"one","name":"Model One"},{"value":"two"}]}]},{"configId":"fast","type":"boolean","currentValue":false},{"configId":"thought_level","type":"select","options":[{"value":"low"},{"value":"high"},{"value":"xhigh"},{"value":"unknown"}]},{"configId":"execution","category":"mode","type":"select","options":[{"value":"plan","name":"Plan","description":"Review changes"}]}]}`,
			ids:      []string{"one", "two"}, names: []string{"Model One", "two"},
			levels: []ai.ModelThinkingLevel{ai.ThinkingLow, ai.ThinkingHigh, ai.ThinkingXHigh},
			modes:  []ACPMode{{ID: "plan", Name: "Plan", Description: "Review changes"}},
		},
		{
			name:     "ignore legacy lists",
			response: `{"sessionId":"discovery","models":{"availableModels":[{"modelId":"legacy","name":"Legacy Model"}]},"modes":{"availableModes":[{"id":"normal","name":"Normal"}]}}`,
			ids:      []string{"default"}, names: []string{"Fixture CLI"},
		},
		{name: "no models", response: `{"sessionId":"discovery"}`, ids: []string{"default"}, names: []string{"Fixture CLI"}},
		{name: "cannot open session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a CLI with a specific discovery response.
			program := filepath.Join(t.TempDir(), "fixture-cli")
			script := `#!/bin/sh
set -eu
IFS= read -r request
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}}}}'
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
			if failures, err := op.Wait(ctx); err != nil || (len(failures) != 0) != (tc.response == "") {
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

func TestUserWaitsForBothAcpPromptAcceptanceAndTurnEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prompt, answer, failure string }{
		{"snapshot", "fixture answer", ""},
		{"late", "fixture answer", ""},
		{"duplicate-error", "fixture answer", ""},
		{"unknown-then-idle", "fixture answer", ""},
		{"max-tokens", "", "max_tokens"},
		{"null-stop", "", "no stop reason"},
		{"rejected", "", "not inserted"},
		{"rejected-no-code", "", AcpUnknownOutcome},
		{"rejected-string-code", "", AcpUnknownOutcome},
		{"rejected-null", "", AcpUnknownOutcome},
		{"rejected-with-result", "", AcpUnknownOutcome},
		{"rejected-no-message", "", AcpUnknownOutcome},
		{"rejected-null-message", "", AcpUnknownOutcome},
		{"rejected-number-message", "", AcpUnknownOutcome},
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
			if answer != tc.answer || (tc.failure == "" && failure != "") || !strings.Contains(failure, tc.failure) || strings.Contains(failure, "private") {
				t.Fatalf("answer=%q, failure=%q; want answer=%q, failure containing %q", answer, failure, tc.answer, tc.failure)
			}
			if strings.HasPrefix(tc.prompt, "rejected-") && ctx.Err() != nil {
				t.Fatal("Dex waited for the deadline after receiving a malformed error response")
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
		{"legacy", "The CLI must support ACP v2. Update the CLI or its ACP adapter."},
		{"busy", "The CLI session is not idle yet."},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			t.Parallel()
			// Given a v1-only CLI or a saved session that requires action.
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

func TestUserCannotPromptAcpWhenConfigUpdateMakesTheSessionBusy(t *testing.T) {
	t.Parallel()
	// Given a CLI that resumes idle and starts work while changing its model.
	a, binding := newACPFixture(t)
	binding.ExternalID = "fixture-session"
	binding.ModelID = "two"
	for _, file := range []string{"saved-session", "config-busy"} {
		if err := os.WriteFile(filepath.Join(binding.Cwd, file), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// When the owner sends input, Dex configures the model but does not send the prompt.
	answer, failure := runACPFixture(t, a, &binding, "blocked")
	if answer != "" || failure != "The CLI session is not idle yet." {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "configured")); err != nil {
		t.Fatal(err)
	}
	// Then Dex gives the CLI time to save after closing stdin.
	if _, err := os.Stat(filepath.Join(binding.Cwd, "saved-on-eof")); err != nil {
		t.Fatalf("CLI did not save on EOF: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "prompted")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected prompt: %v", err)
	}
}

func TestUserGetsAcpAnswerWhenPermissionArrivesAfterIdle(t *testing.T) {
	t.Parallel()
	// Given a CLI that waits for a permission denial after the turn ends.
	a, binding := newACPFixture(t)
	// When the CLI acknowledges the prompt after receiving the denial, the turn still succeeds.
	answer, failure := runACPFixture(t, a, &binding, "late-permission")
	if answer != "fixture answer" || failure != "" {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "cancelled")); err != nil {
		t.Fatal(err)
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
		{"tool-diff", []string{"Diff: new.txt\nDiff: other.txt"}},
		{"tool-join", []string{"/tmp/pro", "/tmp/project", "/tmp/project\nTerminal: build\ndone"}},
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
