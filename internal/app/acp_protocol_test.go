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

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	acpFixtureHello = `"protocolVersion":2,"capabilities":{"session":{"systemPrompt":{},"mcp":{"stdio":{}}}}`
	acpRejected     = "The CLI rejected the ACP prompt. The prompt was not inserted."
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
				if sp := p.SystemPrompt; sp != nil && (sp.Mode != "append" || len(sp.Content) != 1 || sp.Content[0].Type != "text" || sp.Content[0].Text != "Keep each reply short.") {
					t.Fatalf("session/%s has unexpected system prompt: %+v", method, sp)
				}
			}
			first := awaitAcpInputs(t, project, 1)[0].text
			if tc.native && first != "hello" || !tc.native && !strings.HasPrefix(first, "[Bot Instructions]\nKeep each reply short.") ||
				strings.Contains(first, "Dex MCP server") != tc.tools {
				t.Fatalf("unexpected first prompt: %q", first)
			}
			if b := readAcpBinding(t, d, id); b.ProtocolVersion != tc.version || (b.InstructionsHash != "") == tc.native {
				t.Fatalf("negotiated protocol or delivered instructions not recorded: %+v", b)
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
          update '{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"live"}]}' ;;
        clear-commands) update '{"sessionUpdate":"available_commands_update","availableCommands":[]}' ;;
        stream)`, 1)
	fixture = strings.Replace(fixture, acpFixtureHello, `"protocolVersion":2,"capabilities":{"session":{}}`, 1)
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
	// When Dex restarts, details and the first slash command use the active session report.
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
	send("sync context")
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
	send("/usage")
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
