package engine

import (
	"bufio"
	"context"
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
created= resumed=
model=one thinking=low mode=default
v1Session() {
  if [ -e v1-legacy ]; then
    printf '"result":{"sessionId":"fixture-session","models":{"currentModelId":"one","availableModels":[{"modelId":"one"},{"modelId":"two","name":"Model Two"}]},"modes":{"currentModeId":"default","availableModes":[{"id":"default"},{"id":"plan","name":"Plan"}]}}'
    return
  fi
  printf '"result":{"sessionId":"fixture-session","configOptions":[{"id":"model","type":"select","currentValue":"%s","options":[{"value":"one"},{"value":"two"}]},{"id":"thought_level","type":"select","currentValue":"%s","options":[{"value":"low"},{"value":"high"}]},{"id":"mode","type":"select","currentValue":"%s","options":[{"value":"default"},{"value":"plan"}]}]}' "$model" "$thinking" "$mode"
}
while IFS= read -r request; do
  request_id=${request#*'"id":'}
  request_id=${request_id%%,*}
  case "$request" in
    *'"method":"initialize"'*)
      reply 'CLI startup notice'
      reply ''
      reply '{"jsonrpc":"1.0"}'
      if [ -e legacy ]; then
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{}}}'
      elif [ -e v1-load ]; then
        case "$request" in *'"clientCapabilities":{}'*'"clientInfo":{"name":"dex","version":"'*) ;; *) exit 1 ;; esac
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}'
      elif [ -e v1 ]; then
        case "$request" in *'"protocolVersion":2'*) ;; *) exit 1 ;; esac
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}}}'
      else
        reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}}}}'
      fi ;;
    *'"method":"session/new"'*)
      [ ! -e saved-session ]
      created=yes
      if [ -e v1 ]; then
        if [ -e v1-legacy ]; then
          update '{"sessionUpdate":"current_mode_update","currentModeId":"review"}'
        fi
        response "$(v1Session)"
        continue
      fi
      reply '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture-session","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}}'
      if [ -e new-busy ]; then
        update '{"sessionUpdate":"state_update","state":"running"}'
      fi ;;
    *'"method":"session/set_config_option"'*'"sessionId":"fixture-session"'*'"type":"id"'*)
      if [ -e v1 ]; then
        case "$request" in
          *'"configId":"model"'*'"value":"two"'*) model=two ;;
          *'"configId":"thought_level"'*'"value":"high"'*) thinking=high ;;
          *'"configId":"mode"'*'"value":"plan"'*) mode=plan ;;
          *) exit 1 ;;
        esac
        response "$(v1Session)"
      else
        response '"error":{"code":-32602,"message":"fixture rejected the selection"}'
      fi ;;
    *'"method":"session/set_model"'*'"modelId":"two"'*'"sessionId":"fixture-session"'*)
      [ -e v1-legacy ]
      model=two
      response '"result":{}' ;;
    *'"method":"session/set_mode"'*'"modeId":"plan"'*'"sessionId":"fixture-session"'*)
      [ -e v1-legacy ] && [ -z "$resumed" ]
      mode=plan
      response '"result":{}' ;;
    *'"method":"session/load"'*'"sessionId":"fixture-session"'*)
      [ -e v1-load ] && [ -z "$created" ] && [ -e saved-session ] || exit 1
      resumed=yes
      update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"old answer"}}'
      update '{"sessionUpdate":"config_option_update","configOptions":[]}'
      options=$(v1Session)
      update '{"sessionUpdate":"config_option_update","configOptions":'"${options#*'"configOptions":'}"
      reply '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other-session","update":{"sessionUpdate":"config_option_update","configOptions":[]}}}'
      response '"result":{}' ;;
    *'"method":"session/resume"'*'"sessionId":"fixture-session"'*)
      [ ! -e v1-load ]
      case "$request" in *'"replayFrom"'*) exit 1 ;; esac
      if [ -e v1 ]; then
        [ -z "$created" ] && [ -e saved-session ] || exit 1
        resumed=yes
        if [ -e v1-legacy ]; then
          model=two mode=plan
          update '{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","type":"select","currentValue":"two","options":[{"value":"two"}]}]}'
          update '{"sessionUpdate":"current_mode_update","currentModeId":"plan"}'
        fi
        response "$(v1Session)"
        continue
      fi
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
        elif [ -e resume-no-options ]; then
          response '"result":{}'
        else
          response '"result":{"configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one"},{"value":"two"}]}]}'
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
      if [ -e v1 ]; then
        case "$request" in *'"sessionId":"fixture-session"'*) ;; *) exit 1 ;; esac
        [ -n "$created$resumed" ] || exit 1
        update '{"sessionUpdate":"tool_call","toolCallId":"inspect","title":"Inspect project","kind":"read","status":"in_progress","rawInput":{"path":"note.txt"}}'
        case "$request" in
          *'"text":"stop-v1"'*)
            update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Waiting for Stop"}}'
            IFS= read -r cancel
            [ "$cancel" = '{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"fixture-session"}}' ] || exit 1
            reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"options":[{"kind":"allow_once","optionId":"grant"}]}}'
            IFS= read -r decision
            case "$decision" in *'"id":"permission"'*'"outcome":{"outcome":"cancelled"}'*) ;; *) exit 1 ;; esac
            response '"result":{"stopReason":"cancelled"}'
            : > cancelled
            continue ;;
          *'"text":"rpc-error"'*)
            response '"error":{"code":-32603,"message":"private execution detail"}'
            continue ;;
          *'"text":"disconnect"'*)
            update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Partial reply"}}'
            exit 0 ;;
        esac
        update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","status":"completed","content":[{"type":"content","content":{"type":"text","text":"Project inspected"}}]}'
        update '{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Inspecting "}}'
        update '{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"the project"}}'
        update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"fixture "}}'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s: %s %s %s"}}}}\n' "${created:+new}${resumed:+resumed}" "$model" "$thinking" "$mode"
        if [ -e v1-legacy ]; then
          update '{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","type":"select","currentValue":"live","options":[{"value":"live"}]}]}'
          update '{"sessionUpdate":"current_mode_update","currentModeId":"live-mode"}'
        fi
        response '"result":{"stopReason":"end_turn"}'
        continue
      fi
      case "$request" in
        *'"text":"snapshot"'*) update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;
        *'"text":"rejected"'*)
          response '"error":{"code":-32602,"message":"private rejection detail"}'
          continue ;;
      esac
      case "$request" in *'"text":"late"'*) ;; *'"text":"missing-id"'*) response '"result":{}' ;; *) ack ;; esac
      update '{"sessionUpdate":"state_update","state":"running"}'
      case "$request" in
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
        *'"text":"allow-once"'*|*'"text":"no-allow-once"'*)
          options='{"kind":"allow_always","optionId":"permanent"}'
          case "$request" in
            *'"text":"allow-once"'*) options="$options"',{"kind":"allow_once","optionId":"first-grant"},{"kind":"allow_once","optionId":"second-grant"}' ;;
          esac
          reply '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"fixture-session","options":['"$options"']}}'
          IFS= read -r decision
          case "$decision" in
            *'"id":"permission"'*'"outcome":{"optionId":"first-grant","outcome":"selected"}'*) : > approved ;;
            *'"id":"permission"'*'"outcome":{"outcome":"cancelled"}'*)
              : > cancelled
              reply '{"jsonrpc":"2.0","id":"next-permission","method":"session/request_permission","params":{"options":[{"kind":"allow_once","optionId":"new-grant"}]}}'
              IFS= read -r decision
              case "$decision" in
                *'"id":"next-permission"'*'"outcome":{"outcome":"cancelled"}'*) : > cancelled-next ;;
                *) exit 1 ;;
              esac ;;
            *) exit 1 ;;
          esac ;;
        *'"text":"blocked-stdin"'*)
          printf '%s' '{"jsonrpc":"2.0","method":"session/request_permission","id":"'
          /usr/bin/head -c 1048576 /dev/zero | /usr/bin/tr '\000' x
          reply '","params":{"sessionId":"fixture-session","options":[{"kind":"allow_once","optionId":"grant"}]}}'
          # The permission response is larger than the input pipe.
          kill -STOP "$$" ;;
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
        *'"text":"late"'*) ack ;;
      esac ;;
    *) exit 1 ;;
  esac
done
: > saved-session
`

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
			session, err := catalog.probeACP(t.Context(), ProviderSettings{Command: "gemini"})
			if err != nil || session.ID != "fixture-session" {
				t.Fatalf("probe from login PATH: session %q, error %v", session.ID, err)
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
		modes          []ACPMode
	}{
		{
			name:     "config options",
			response: `{"sessionId":"discovery","configOptions":[{"configId":"mode","category":"other","type":"select","options":[{"value":"wrong"}]},{"configId":"model","type":"select","options":[{"value":"fallback"}]},{"id":"legacy","category":"model","type":"select","options":[{"value":"wrong"}]},{"configId":"llm","id":42,"category":"model","type":"select","options":[{"groupId":"recommended","name":"Recommended","options":[{"value":"one","name":"Model One"},{"value":"two"}]}]},{"configId":"fast","type":"boolean","currentValue":false},{"configId":"thought_level","type":"select","options":[{"value":"low"},{"value":"high"},{"value":"xhigh"},{"value":"unknown"}]},{"configId":"execution","category":"mode","type":"select","options":[{"value":"plan","name":"Plan","description":"Review changes"}]}]}`,
			ids:      []string{"one", "two"}, names: []string{"Model One", "two"},
			levels: []ai.ModelThinkingLevel{ai.ThinkingLow, ai.ThinkingHigh, ai.ThinkingXHigh},
			modes:  []ACPMode{{ID: "plan", Name: "Plan", Description: "Review changes"}},
		},
		{
			name: "v1 option IDs", v1: true,
			response: `{"sessionId":"discovery","configOptions":[{"id":"llm","category":"model","type":"select","options":[{"value":"one","name":"Model One"}]},{"id":"thought_level","type":"select","options":[{"value":"high"}]},{"id":"mode","type":"select","options":[{"value":"plan","name":"Plan"}]}]}`,
			ids:      []string{"one"}, names: []string{"Model One"},
			levels: []ai.ModelThinkingLevel{ai.ThinkingHigh},
			modes:  []ACPMode{{ID: "plan", Name: "Plan"}},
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
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}},"agentCapabilities":false}}'
IFS= read -r request
case "$request" in *'"method":"session/new"'*'dex-acp-probe-'*'"mcpServers":[]'*) ;; *) exit 1 ;; esac
`
			if tc.v1 {
				script = strings.Replace(script, `"protocolVersion":2,"capabilities":{"session":{}},"agentCapabilities":false`, `"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}`, 1)
			}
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
	binding.ModelID, binding.ThinkingLevel, binding.Mode = "two", "high", "plan"
	// When the user sends two messages in the same session.
	for i, want := range []string{"fixture new: two high plan", "fixture resumed: two high plan"} {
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
		response.finish(failure, "")
		items := (projection{}).assistantItems(response.msg, "answer", nil, nil, false, true)
		if len(items) != 1 || items[0].Kind != "tool" || items[0].Name != "ACP: Inspect project" || items[0].Status != "done" || items[0].Output != "Project inspected" || items[0].Args["path"] != "note.txt" {
			t.Fatalf("turn %d: tool cards=%+v", i+1, items)
		}
	}
}

func TestUserSeesDexToolsOfTheCLIUnderTheirDexNames(t *testing.T) {
	t.Parallel()
	// Given a CLI that calls a Dex tool, another MCP tool, and a command whose title imitates a Dex tool.
	response := newAcpResponse(nil)
	for _, update := range []AcpToolUpdate{
		{ID: "dex", Name: "mcp__dex__session_new", Title: "dex: session_new"},
		{ID: "other", Name: "mcp__notes__session_new", Title: "notes: session_new"},
		{ID: "bash", Name: "Bash", Title: "mcp__dex__session_new"},
	} {
		response.tool(1, update)
		// When the call ends, its update has no name.
		response.tool(1, AcpToolUpdate{ID: update.ID, Status: "completed", Output: new(`{"id":"7"}`)})
	}
	response.finish("", "")
	// Then only the Dex call gets the name that the Web shows as a child card.
	var names []string
	for _, item := range (projection{}).assistantItems(response.msg, "answer", nil, nil, false, true) {
		names = append(names, item.Name)
	}
	if want := []string{"session_new", "ACP: notes: session_new", "ACP: mcp__dex__session_new"}; !slices.Equal(names, want) {
		t.Fatalf("tool names = %q; want %q", names, want)
	}
}

func TestUserLoadsAcpV1OptionsWithoutSeeingReplayedText(t *testing.T) {
	t.Parallel()
	// Given a CLI that reports options in notifications during load.
	a, binding := newACPv1Fixture(t)
	binding.ModelID, binding.Mode = "one", "default"
	if err := os.WriteFile(filepath.Join(binding.Cwd, "v1-load"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// When the owner sends two messages, both use the saved choices.
	for _, want := range []string{"fixture new: one low default", "fixture resumed: one low default"} {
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

func TestUserCannotPromptAcpV1WithAnUnknownMode(t *testing.T) {
	t.Parallel()
	// Given a mode that is absent from the CLI's options.
	a, binding := newACPv1Fixture(t)
	binding.Mode = "missing"
	// When the user sends a message, Dex rejects the mode before sending it.
	answer, failure := runACPFixture(t, a, &binding, "blocked")
	if answer != "" || failure != `ACP option is not available: mode "missing"` {
		t.Fatalf("answer=%q, failure=%q", answer, failure)
	}
	if _, err := os.Stat(filepath.Join(binding.Cwd, "prompted")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected prompt: %v", err)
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
	// Then Dex warns that the prompt may have changed the project.
	if answer != "" || failure != acpPromptError || len(tools) != 1 || tools[0].ID != "inspect" {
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
			if answer != tc.answer || (tc.failure == "" && failure != "") || !strings.Contains(failure, tc.failure) || strings.Contains(failure, "private") {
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

func TestUserControlsAcpOneTimePermissions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		prompt   string
		enabled  bool
		approved bool
	}{
		{name: "off", prompt: "allow-once"},
		{name: "on", prompt: "allow-once", enabled: true, approved: true},
		{name: "no one-time option", prompt: "no-allow-once", enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, binding := newACPFixture(t)
			binding.AutoApprove = tc.enabled
			answer, failure := runACPFixture(t, a, &binding, tc.prompt)
			if tc.approved {
				if answer != "fixture answer" || failure != "" {
					t.Fatalf("answer=%q, failure=%q", answer, failure)
				}
				if _, err := os.Stat(filepath.Join(binding.Cwd, "approved")); err != nil {
					t.Fatal(err)
				}
			} else {
				if answer != "" || !strings.Contains(failure, "Dex denied") {
					t.Fatalf("answer=%q, failure=%q", answer, failure)
				}
				if _, err := os.Stat(filepath.Join(binding.Cwd, "cancelled-next")); err != nil {
					t.Fatal(err)
				}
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
