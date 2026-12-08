package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	acpFixtureHello  = `"protocolVersion":2,"capabilities":{"session":{"systemPrompt":{},"mcp":{"stdio":{}}}}`
	acpRejected      = "The CLI rejected the ACP prompt. The prompt was not inserted."
	acpLifecycleNote = "Do not start background work or schedules. Do not use Bash run_in_background. The CLI process ends with the turn."
)

func TestUserSendsAcpInstructionsByNegotiatedCapability(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, hello   string
		version       int64
		native, tools bool
	}{
		{"generic-native", `"protocolVersion":2,"capabilities":{"session":{"systemPrompt":{},"mcp":{"http":{}}}}`, 2, true, false},
		{"codex-acp", `"protocolVersion":2,"capabilities":{"session":{"systemPrompt":null,"mcp":{"stdio":null}}}`, 2, false, false},
		{"pi-acp", `"protocolVersion":2,"capabilities":{"session":{"mcp":{"stdio":{}}}}`, 2, false, true},
		{"agy", `"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}`, 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a CLI with its own negotiated capabilities and a Bot with instructions.
			d := startDex(t, t.TempDir(), "")
			fixture := strings.Replace(acpSessionCLI, acpFixtureHello, tc.hello, 1)
			if tc.version == 1 {
				fixture = strings.NewReplacer(
					`"configId":`, `"id":`,
					`      printf '{"jsonrpc":"2.0","id":%s,"result":{"messageId":"user"}}\n' "$next"`, `      :`,
					`,"messageId":"answer"`, ``,
					`      update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;`,
					`      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next" ;;`,
				).Replace(fixture)
			}
			registerAcpFixtureCLI(t, d, tc.name, fixture)
			setAcpBotInstructions(t, d, "Keep each reply short.")
			project := t.TempDir()
			writeFile(t, filepath.Join(project, "acp-capture-mcp"), "")
			id := newMachineACPSession(t, d, "", project)

			// When a turn starts, both setup requests contain only the features the CLI supports.
			d.send(t, id, "hello")
			d.watch(t, id).until(t, "first answer", answeredWith("hello"))
			d.waitSettled(t, id)
			methods := []string{"new", "resume"}
			if tc.version == 1 {
				methods = []string{"new"}
			}
			for _, method := range methods {
				var wire struct {
					Params struct {
						Meta         map[string]any `json:"_meta"`
						MCPServers   []any          `json:"mcpServers"`
						SystemPrompt *struct {
							Mode    string `json:"mode"`
							Content []struct {
								Type string `json:"type"`
								Text string `json:"text"`
							} `json:"content"`
						} `json:"systemPrompt"`
					} `json:"params"`
				}
				raw := waitTaskFile(t, filepath.Join(project, "acp-mcp-"+method))
				if err := json.Unmarshal([]byte(raw), &wire); err != nil {
					t.Fatal(err)
				}
				p := wire.Params
				if p.Meta != nil || (len(p.MCPServers) != 0) != tc.tools || (p.SystemPrompt != nil) != tc.native {
					t.Fatalf("session/%s has unexpected setup fields: %+v", method, p)
				}
				if sp := p.SystemPrompt; sp != nil && (sp.Mode != "append" || len(sp.Content) != 1 || sp.Content[0].Type != "text" || sp.Content[0].Text != "Keep each reply short.\n\n"+acpLifecycleNote) {
					t.Fatalf("session/%s has unexpected system prompt: %+v", method, sp)
				}
			}
			first := awaitAcpInputs(t, project, 1)[0].text
			if tc.native && first != "hello" || !tc.native && (!strings.HasPrefix(first, "[Bot Instructions]\n") || !strings.Contains(first, "Keep each reply short.")) ||
				strings.Contains(first, "Dex MCP server") != tc.tools || strings.Contains(first, "You are the main bot loop") != tc.tools {
				t.Fatalf("unexpected first prompt: %q", first)
			}
			if b := readAcpBinding(t, d, id); b.ProtocolVersion != tc.version || b.InstructionsHash == "" {
				t.Fatalf("negotiated protocol or delivered instructions not recorded: %+v", b)
			}
		})
	}
}

func acpNativePromptText(t *testing.T, raw []byte) string {
	t.Helper()
	var sp struct {
		Mode    string `json:"mode"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &sp); err != nil || sp.Mode != "append" || len(sp.Content) != 1 || sp.Content[0].Type != "text" {
		t.Fatalf("unexpected native system prompt: %s (%v)", raw, err)
	}
	return sp.Content[0].Text
}

func TestUserAntigravityAppendsAndClearsInstructionsInTheSameAcpSession(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"resume", "load"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			capability := `"sessionCapabilities":{"resume":{}}`
			if method == "load" {
				capability = `"loadSession":true`
			}
			fixture := strings.Replace(acpV1ControlsFixture(), `"sessionCapabilities":{"resume":{}}`, capability+`,"_meta":{"antigravity":{"systemPrompt":{"append":true}}}`, 1)
			if method == "load" {
				fixture = strings.Replace(fixture, `"method":"session/resume"`, `"method":"session/load"`, 1)
			}
			registerAcpFixtureCLI(t, d, "agy", fixture)
			project := t.TempDir()
			writeFile(t, filepath.Join(project, "acp-capture-mcp"), "")
			id := newMachineACPSession(t, d, "", project)
			read := func(method string) string {
				t.Helper()
				var wire struct {
					Params struct {
						Meta struct {
							Antigravity struct {
								SystemPrompt struct {
									Append string `json:"append"`
								} `json:"systemPrompt"`
							} `json:"antigravity"`
						} `json:"_meta"`
						SystemPrompt any `json:"systemPrompt"`
					} `json:"params"`
				}
				if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(project, "acp-mcp-"+method))), &wire); err != nil || wire.Params.SystemPrompt != nil {
					t.Fatalf("unexpected session/%s system prompt: %+v (%v)", method, wire, err)
				}
				return wire.Params.Meta.Antigravity.SystemPrompt.Append
			}
			const marker = "Antigravity fixture instructions."
			setAcpBotInstructions(t, d, marker)
			d.send(t, id, "first")
			d.watch(t, id).until(t, "first answer", answered("new: first"))
			d.waitSettled(t, id)
			first := read("new")
			if !strings.Contains(first, marker) || !strings.Contains(first, "Use memory_* for Bot memory.") {
				t.Fatal("session/new did not append the Bot instructions and granted tool guidance")
			}
			prior := readAcpBinding(t, d, id)
			setAcpBotInstructions(t, d, "")
			d.send(t, id, "after clearing")
			d.watch(t, id).until(t, "resumed answer", answered("loaded: after clearing"))
			d.waitSettled(t, id)
			// The fixture names its setup capture by phase for both resume methods.
			updated := read("resume")
			if strings.Contains(updated, marker) || !strings.Contains(updated, "Use memory_* for Bot memory.") {
				t.Fatalf("session/%s did not deliver the new assembled prompt", method)
			}
			binding := readAcpBinding(t, d, id)
			if binding.ExternalID != prior.ExternalID || binding.InstructionsHash == "" || binding.InstructionsHash == prior.InstructionsHash {
				t.Fatalf("expected a new instruction hash on the original CLI session: %+v", binding)
			}
			if log := awaitAcpInputs(t, project, 2); log[0].text != "first" || log[1].text != "after clearing" {
				t.Fatalf("native instructions leaked into user messages: %+v", log)
			}
		})
	}
}

func TestUserAppliesChangedAcpInstructionsAfterInsertion(t *testing.T) {
	t.Parallel()
	// Given a CLI without native system prompts and a Bot with instructions.
	dir, home, project := t.TempDir(), t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	registerAcpFixtureCLI(t, d, "codex-acp", strings.Replace(acpSessionCLI, acpFixtureHello, `"protocolVersion":2,"capabilities":{"session":{}}`, 1))
	setAcpBotInstructions(t, d, "First instructions.")
	id := newMachineACPSession(t, d, "", project)
	send := func(text string) {
		d.send(t, id, text)
		d.watch(t, id).until(t, text, answeredWith(text))
		d.waitSettled(t, id)
	}
	send("/first")
	if b := readAcpBinding(t, d, id); b.InstructionsHash != "" {
		t.Fatal("a slash command must not deliver the instructions")
	}
	send("deliver first")
	prior := readAcpBinding(t, d, id)
	if prior.InstructionsHash == "" {
		t.Fatal("the accepted prompt did not record the instructions")
	}

	// When the instructions change, a slash command stays bare, and rejection does not record delivery.
	setAcpBotInstructions(t, d, "Second instructions.")
	send("/second")
	preReject := readAcpBinding(t, d, id)
	marker := filepath.Join(project, "acp-reject-prompt")
	writeFile(t, marker, "")
	waitACPFailure(t, d, d.send(t, id, "rejected update"), acpRejected)
	if b := readAcpBinding(t, d, id); b.InstructionsHash != prior.InstructionsHash || b.SeenInput != preReject.SeenInput {
		t.Fatalf("a rejected prompt changed the delivery record: %+v", b)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// Then a restart preserves the pending update, and the next accepted prompt delivers it once.
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	waitAcpProvider(t, d)
	send("deliver update")
	delivered := readAcpBinding(t, d, id)
	if delivered.InstructionsHash == "" || delivered.InstructionsHash == prior.InstructionsHash || delivered.ExternalID != prior.ExternalID {
		t.Fatalf("the resumed session did not record the updated instructions: %+v", delivered)
	}
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	waitAcpProvider(t, d)
	send("no duplicate")
	inputs := awaitAcpInputs(t, project, 6)
	want := []string{"/first", "[Bot Instructions]\nFirst instructions.", "/second",
		"[Updated Bot Instructions]\nSecond instructions.", "[Updated Bot Instructions]\nSecond instructions.", "no duplicate"}
	for i, prefix := range want {
		if !strings.HasPrefix(inputs[i].text, prefix) || !strings.HasPrefix(prefix, "[") && inputs[i].text != prefix {
			t.Fatalf("prompt %d = %q, want %q", i+1, inputs[i].text, prefix)
		}
	}
}

func TestUserKeepsAcpReportsAcrossRestartUntilSessionReplacement(t *testing.T) {
	t.Parallel()
	// Given discovery and the active session report different commands.
	dir, home, project := t.TempDir(), t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	fixture := strings.Replace(acpSessionCLI, `"$session" "$options" ;;`, `"$session" "$options"
      case "$cwd" in *dex-acp-probe-*)
        update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"usage"}]}' ;;
      esac ;;`, 1)
	fixture = strings.Replace(fixture, `case "$text" in
        stream)`, `case "$text" in
        *first)
          update '{"sessionUpdate":"usage_update","used":50,"size":100,"cost":{"amount":1,"currency":"USD"}}'
          update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"live"}]}'
          : > acp-live-commands ;;
        clear-commands)
          update '{"sessionUpdate":"available_commands_update","availableCommands":[]}'
          /bin/rm -f acp-live-commands ;;
        stream)`, 1)
	fixture = strings.NewReplacer(
		acpFixtureHello, `"protocolVersion":2,"capabilities":{"session":{}}`,
		`      if [ -f acp-commands ]; then`, `      if [ -f acp-live-commands ]; then
        update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"live"}]}'
      fi
      if [ -f acp-clear-cost ]; then
        update '{"sessionUpdate":"usage_update","used":51,"size":100,"cost":null}'
        update '{"sessionUpdate":"usage_update","used":52,"size":100}'
      fi
      if [ -f acp-commands ]; then`,
		`      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s}}\n' "$request_id" "$options"`, `      if [ -f acp-response-commands ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s,"availableCommands":[{"name":"response"}]}}\n' "$request_id" "$options"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s}}\n' "$request_id" "$options"
      fi`,
	).Replace(fixture)
	provider := registerAcpFixtureCLI(t, d, "reporting-cli", fixture)
	if provider.AcpCommands == nil || len(*provider.AcpCommands) != 1 || (*provider.AcpCommands)[0].Name != "usage" {
		t.Fatalf("unexpected discovery commands: %+v", provider.AcpCommands)
	}
	setAcpBotInstructions(t, d, "Keep each reply short.")
	id := newMachineACPSession(t, d, "", project)
	send := func(text string) {
		d.send(t, id, text)
		d.watch(t, id).until(t, text, answeredWith(text))
		d.waitSettled(t, id)
	}
	reject := func() {
		marker := filepath.Join(project, "acp-reject-prompt")
		writeFile(t, marker, "")
		waitACPFailure(t, d, d.send(t, id, "missed input"), acpRejected)
		if err := os.Remove(marker); err != nil {
			t.Fatal(err)
		}
	}
	send("first")
	reject()
	// After restart, details use the saved report. This CLI reannounces its commands in a resume notification.
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	waitAcpProvider(t, d)
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	var after api.Session
	d.must(t, http.MethodGet, path, nil, &after)
	if after.AcpUsage == nil || after.AcpUsage.Used != 50 || after.AcpUsage.Size != 100 || after.AcpUsage.Cost == nil || after.AcpUsage.Cost.Amount != 1 ||
		after.AcpCommands == nil || len(*after.AcpCommands) != 1 || (*after.AcpCommands)[0].Name != "live" {
		t.Fatalf("reports after restart: usage=%+v, commands=%+v", after.AcpUsage, after.AcpCommands)
	}
	waitACPFailure(t, d, d.send(t, id, "/live"), "Send a normal message first, then run /live. The CLI must first receive the earlier messages.")
	if inputs := readAcpInputs(t, project); len(inputs) != 2 {
		t.Fatalf("the slash command reached the CLI: %+v", inputs)
	}
	writeFile(t, filepath.Join(project, "acp-response-commands"), "")
	send("sync context")
	after = api.Session{}
	d.must(t, http.MethodGet, path, nil, &after)
	if after.AcpCommands == nil || len(*after.AcpCommands) != 1 || (*after.AcpCommands)[0].Name != "response" {
		t.Fatalf("the resume response must override commands from an earlier notification: %+v", after.AcpCommands)
	}
	for _, marker := range []string{"acp-live-commands", "acp-response-commands"} {
		if err := os.Remove(filepath.Join(project, marker)); err != nil {
			t.Fatal(err)
		}
	}
	send("without commands")
	after = api.Session{}
	d.must(t, http.MethodGet, path, nil, &after)
	if after.AcpCommands == nil || len(*after.AcpCommands) != 0 {
		t.Fatalf("a v2 resume with no commands must clear the saved list: %+v", after.AcpCommands)
	}
	send("clear-commands")
	reject()

	// Then an explicitly empty report also survives a restart and suppresses discovery.
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	waitAcpProvider(t, d)
	after = api.Session{}
	d.must(t, http.MethodGet, path, nil, &after)
	if after.AcpCommands == nil || len(*after.AcpCommands) != 0 {
		t.Fatalf("expected explicitly empty commands: %+v", after.AcpCommands)
	}
	writeFile(t, filepath.Join(project, "acp-clear-cost"), "")
	send("/usage")
	after = api.Session{}
	d.must(t, http.MethodGet, path, nil, &after)
	if usage := after.AcpUsage; usage == nil || usage.Used != 52 || usage.Cost != nil {
		t.Fatalf("an explicit null must clear the saved cost even if the next update omits cost: %+v", usage)
	}
	if b := readAcpBinding(t, d, id); b.CommandsJson != "[]" || b.ProtocolVersion != 2 || b.InstructionsHash == "" {
		t.Fatalf("active binding report: %+v", b)
	}

	// If replacement creation fails, the reused row has no reports from the old CLI session.
	writeFile(t, filepath.Join(project, "acp-forgot-session"), "")
	writeFile(t, filepath.Join(project, "acp-login-required"), "")
	waitACPFailure(t, d, d.send(t, id, "replace"), "Log in to the CLI on the Dex host. Then send a new message.")
	if b := readAcpBinding(t, d, id); b.ProtocolVersion != 0 || b.UsageJson != "" || b.CommandsJson != "" || b.InstructionsHash != "" {
		t.Fatalf("replacement retained metadata: %+v", b)
	}
}

func TestUserKeepsAcpSessionWhenNativeInstructionsAreRejectedOrCleared(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	invalid := `      case "$request" in *'Invalid instructions.'*) printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"system prompt exceeds CLI limit"}}\n' "$request_id"; continue ;; esac`
	fixture := strings.NewReplacer(
		acpFixtureHello, `"protocolVersion":2,"capabilities":{"session":{"systemPrompt":{}}}`,
		`      printf '%s\n' new >> acp-creation`, invalid+"\n"+`      printf '%s\n' new >> acp-creation`,
		`      state=idle`, invalid+"\n"+`      state=idle`,
	).Replace(acpSessionCLI)
	registerAcpFixtureCLI(t, d, "native-instructions-cli", fixture)
	setAcpBotInstructions(t, d, "Previous instructions.")
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "acp-capture-mcp"), "")
	id := newMachineACPSession(t, d, "", project)
	d.send(t, id, "first")
	d.watch(t, id).until(t, "first answer", answered("new: first"))
	d.waitSettled(t, id)
	prior := readAcpBinding(t, d, id)
	if prior.InstructionsHash == "" {
		t.Fatal("a successful setup must record the native instructions")
	}

	setAcpBotInstructions(t, d, "Invalid instructions.")
	waitACPFailure(t, d, d.send(t, id, "rejected"), "The CLI could not resume the original ACP session. No prompt was sent.")
	if b := readAcpBinding(t, d, id); b.ExternalID != prior.ExternalID || b.SeenInput != prior.SeenInput || b.InstructionsHash != prior.InstructionsHash {
		t.Fatalf("a resume parameter error changed the binding: %+v", b)
	}

	setAcpBotInstructions(t, d, "")
	d.send(t, id, "after clearing instructions")
	d.watch(t, id).until(t, "resumed answer", answeredWith("after clearing instructions"))
	d.waitSettled(t, id)
	var resumed struct {
		Params struct {
			SystemPrompt struct {
				Mode    string `json:"mode"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"systemPrompt"`
		} `json:"params"`
	}
	raw := waitTaskFile(t, filepath.Join(project, "acp-mcp-resume"))
	if err := json.Unmarshal([]byte(raw), &resumed); err != nil {
		t.Fatal(err)
	}
	sp := resumed.Params.SystemPrompt
	if sp.Mode != "append" || len(sp.Content) != 1 || sp.Content[0].Type != "text" || sp.Content[0].Text != acpLifecycleNote {
		t.Fatalf("resume did not replace the cleared instructions: %+v", sp)
	}
	if b := readAcpBinding(t, d, id); b.ExternalID != prior.ExternalID || b.InstructionsHash == "" || b.InstructionsHash == prior.InstructionsHash {
		t.Fatalf("expected the original CLI session without Bot instructions: %+v", b)
	}
}

func TestUserQueuesAcpSteerAfterCliChangesSelectedConfiguration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		settings map[string]string
		update   string
	}{
		{"mode", map[string]string{"acpMode": "default"}, `{"sessionUpdate":"current_mode_update","currentModeId":"auto"}`},
		{"model", map[string]string{"provider": acpProviderID, "modelId": "model-a"}, `{"sessionUpdate":"config_option_update","configOptions":[{"configId":"model","type":"select","currentValue":"model-b","options":[{"value":"model-b"}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			fixture := strings.Replace(acpSessionCLI, `        stream)`, `        config-change)
          update '`+tc.update+`'
          update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"Changed configuration."}}'
          read -r release < acp-release
          update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'
          continue ;;
        stream)`, 1)
			registerAcpFixtureCLI(t, d, "config-cli", fixture)
			project := t.TempDir()
			release := holdAcpMCP(t, project)
			if err := os.Remove(filepath.Join(project, "acp-capture-mcp")); err != nil {
				t.Fatal(err)
			}
			id := newMachineACPSession(t, d, "", project)
			d.must(t, http.MethodPatch, sessionPath(id, "settings"), tc.settings, nil)
			w := d.watch(t, id)
			d.send(t, id, "config-change")
			w.until(t, "CLI configuration changed", func(tr *transcript) bool {
				return tr.running && lastItem(tr).Text == "Changed configuration."
			})
			d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": uuid.NewV7().String(), "text": "follow-up", "mode": "steer"}, nil, http.StatusAccepted)
			if _, err := fmt.Fprintln(release, "release"); err != nil {
				t.Fatal(err)
			}
			w.until(t, "follow-up runs in a separate turn", answered("loaded: follow-up"))
		})
	}
}

func registerAcpFixtureCLI(t *testing.T, d *dex, name, script string) api.Provider {
	t.Helper()
	program := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var p api.Provider
	d.must(t, http.MethodPut, "/api/settings/providers/"+acpProviderID, map[string]string{"api": "acp", "command": program, "args": "acp"}, &p)
	return p
}

func setAcpBotInstructions(t *testing.T, d *dex, text string) {
	t.Helper()
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Instructions = text
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
}

func readAcpBinding(t *testing.T, d *dex, id int64) sqlc.AcpBinding {
	t.Helper()
	b, err := sqlc.New(sessionDB(t, d)).GetAcpBinding(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func waitAcpProvider(t *testing.T, d *dex) {
	t.Helper()
	eventually(t, "ACP provider ready", func() (bool, any) {
		models := d.models(t)
		return slices.Contains(models, acpProviderID+"/default"), models
	})
}
