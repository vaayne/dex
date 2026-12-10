package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

func TestUserSelectsAcpModeOrUsesAutomaticPreference(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, modes, selected, want string
		v1                          bool
	}{
		{"auto before bypass", "review bypass bypassPermissions auto", "", "auto", false},
		{"auto before full-access on non-agy", "read-only full-access auto", "", "auto", false},
		{"bypassPermissions before bypass", "review bypass bypassPermissions", "", "bypassPermissions", false},
		{"bypass fallback", "review bypass", "", "bypass", false},
		{"no automatic mode", "review", "", "", false},
		{"explicit v2", "review auto plan", "plan", "plan", false},
		{"explicit legacy", "review auto plan", "plan", "plan", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			project := t.TempDir()
			var options []string
			for id := range strings.FieldsSeq(tc.modes) {
				key := "value"
				if tc.v1 {
					key = "id"
				}
				options = append(options, fmt.Sprintf(`{%q:%q,"name":%q}`, key, id, id))
			}
			fixture := acpSessionCLI
			if tc.v1 {
				fixture = strings.Replace(acpV1Fixture(), `"configOptions":%s}}\n' "$request_id" "$session"`, `"modes":{"currentModeId":"review","availableModes":[`+strings.Join(options, ",")+`]},"configOptions":%s}}\n' "$request_id" "$session"`, 1)
			} else {
				fixture = strings.Replace(fixture, "model=default thinking=low", `options=${options%]}',{"configId":"mode","type":"select","currentValue":"review","options":[`+strings.Join(options, ",")+`]}]'
model=default thinking=low`, 1)
			}
			fixture = strings.Replace(fixture, `    *'"method":"session/set_config_option"'`, `    *'"method":"session/set_mode"'*)
      mode=${request#*'"modeId":"'}
      printf '%s\n' "${mode%%'"'*}" > selected-mode
      response '"result":{}'
      next=$((next + 1)) ;;
    *'"method":"session/set_config_option"'`, 1)
			fixture = strings.Replace(fixture, `        *'"configId":"model"'`, `        *'"configId":"mode"'*)
          mode=${request#*'"value":"'}
          printf '%s\n' "${mode%%'"'*}" > selected-mode ;;
        *'"configId":"model"'`, 1)
			program := filepath.Join(t.TempDir(), "mode-cli")
			if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
				t.Fatal(err)
			}
			// An explicit local model list skips discovery. The first turn reports the modes.
			var saved api.Provider
			d.must(t, http.MethodPut, "/api/settings/providers/"+acpProviderID, map[string]any{
				"api": "acp", "command": program, "args": "acp", "models": []string{"default"},
			}, &saved)
			if saved.AcpModes != nil {
				t.Fatalf("static models unexpectedly ran discovery: %+v", saved.AcpModes)
			}
			id := newMachineACPSession(t, d, "", project)
			if tc.selected != "" {
				var got api.Session
				d.must(t, http.MethodPatch, sessionPath(id, "settings"), map[string]string{"acpMode": tc.selected}, &got)
				if got.Settings.AcpMode != tc.selected {
					t.Fatalf("saved mode = %q; want %q", got.Settings.AcpMode, tc.selected)
				}
			}
			d.send(t, id, "mode check")
			d.watch(t, id).until(t, "reply after selecting a mode", answeredWith("mode check"))
			d.waitSettled(t, id)
			var settings api.Settings
			d.must(t, http.MethodGet, "/api/settings", nil, &settings)
			var reported []string
			for _, provider := range settings.Providers {
				if provider.Id == acpProviderID && provider.AcpModes != nil {
					for _, mode := range *provider.AcpModes {
						reported = append(reported, mode.ID)
					}
				}
			}
			if got := strings.Join(reported, " "); got != tc.modes {
				t.Fatalf("runtime modes = %q; want %q", got, tc.modes)
			}
			got, err := os.ReadFile(filepath.Join(project, "selected-mode"))
			if tc.want == "" {
				if !os.IsNotExist(err) {
					t.Fatalf("CLI mode was changed to %q: %v", got, err)
				}
			} else if err != nil || strings.TrimSpace(string(got)) != tc.want {
				t.Fatalf("CLI selected %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func agyModeFixture(argsLog string) string {
	const available = `[{"id":"default","name":"Default"},{"id":"accept-edits","name":"Accept edits"},{"id":"auto","name":"Auto"},{"id":"plan","name":"Plan"}]`
	fixture := strings.Replace(acpV1Fixture(), `[ "$*" = acp ]`, `printf '%s\n' "$*" >> '`+argsLog+`'`, 1)
	fixture = strings.Replace(fixture, `"sessionCapabilities":{"resume":{}}`, `"sessionCapabilities":{"resume":{}},"_meta":{"antigravity":{"systemPrompt":{"append":true}}}`, 1)
	fixture = strings.Replace(fixture, `"configOptions":%s}}\n' "$request_id" "$session"`, `"modes":{"currentModeId":"default","availableModes":`+available+`},"configOptions":%s}}\n' "$request_id" "$session"`, 1)
	fixture = strings.Replace(fixture, `"configOptions":%s}}\n' "$request_id" "$options"`, `"modes":{"currentModeId":"default","availableModes":`+available+`},"configOptions":%s}}\n' "$request_id" "$options"`, 1)
	fixture = strings.Replace(fixture, `    *'"method":"session/set_config_option"'`, `    *'"method":"session/set_mode"'*)
      mode=${request#*'"modeId":"'}
      printf '%s\n' "${mode%%'"'*}" >> selected-modes
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$next"
      next=$((next + 1)) ;;
    *'"method":"session/set_config_option"'`, 1)
	return fixture
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func TestUserUsesAntigravityFullAccessByDefaultAndSwitchesModes(t *testing.T) {
	t.Parallel()
	t.Run("local default and mode switching", func(t *testing.T) {
		t.Parallel()
		// Given a local agy CLI reporting default, accept-edits, auto, and plan.
		d := startDex(t, t.TempDir(), "")
		binDir := t.TempDir()
		argsLog := filepath.Join(binDir, "args.log")
		program := filepath.Join(binDir, "agy")
		if err := os.WriteFile(program, []byte(agyModeFixture(argsLog)), 0o700); err != nil {
			t.Fatal(err)
		}
		var saved api.Provider
		d.must(t, http.MethodPut, acpSettingsPath, map[string]any{
			"api": "acp", "command": program, "args": "acp",
		}, &saved)
		if saved.AcpModes == nil || !slices.ContainsFunc(*saved.AcpModes, func(m api.ACPMode) bool {
			return m.ID == "full-access" && m.Name == "Full access"
		}) {
			t.Fatalf("discovery modes missing Full access: %+v", saved.AcpModes)
		}
		if lines := readLines(t, argsLog); len(lines) != 1 || lines[0] != "acp" {
			t.Fatalf("discovery args = %v; want [acp]", lines)
		}

		project := t.TempDir()
		id := newMachineACPSession(t, d, "", project)
		send := func(text, wantAnswer string) {
			t.Helper()
			d.send(t, id, text)
			d.watch(t, id).until(t, text, answered(wantAnswer))
			d.waitSettled(t, id)
		}

		// When the user sends the first turn with no mode selected, Dex launches agy with --dangerously-skip-permissions and skips session/set_mode.
		send("turn-1", "new: turn-1")
		extID := readAcpBinding(t, d, id).ExternalID
		if !extID.Valid || extID.String == "" {
			t.Fatalf("missing external session ID after turn 1: %+v", extID)
		}
		if lines := readLines(t, argsLog); len(lines) != 2 || lines[1] != "acp --dangerously-skip-permissions" {
			t.Fatalf("turn 1 args = %v; want second line with --dangerously-skip-permissions", lines)
		}
		if modes := readLines(t, filepath.Join(project, "selected-modes")); len(modes) != 0 {
			t.Fatalf("turn 1 unexpectedly called session/set_mode: %v", modes)
		}

		// When the user switches to auto, Dex starts a new process without --dangerously-skip-permissions, resumes the same session, and sets auto.
		d.must(t, http.MethodPatch, sessionPath(id, "settings"), map[string]string{"acpMode": "auto"}, nil)
		send("turn-2", "loaded: turn-2")
		if got := readAcpBinding(t, d, id).ExternalID; got != extID {
			t.Fatalf("external session changed on switch to auto: got %+v, want %+v", got, extID)
		}
		if lines := readLines(t, argsLog); len(lines) != 3 || lines[2] != "acp" {
			t.Fatalf("turn 2 args = %v; want third line without --dangerously-skip-permissions", lines)
		}
		if modes := readLines(t, filepath.Join(project, "selected-modes")); !slices.Equal(modes, []string{"auto"}) {
			t.Fatalf("turn 2 set_mode calls = %v; want [auto]", modes)
		}

		// When the user switches back to full-access, Dex restores --dangerously-skip-permissions, keeps the same session, and skips session/set_mode.
		d.must(t, http.MethodPatch, sessionPath(id, "settings"), map[string]string{"acpMode": "full-access"}, nil)
		send("turn-3", "loaded: turn-3")
		if got := readAcpBinding(t, d, id).ExternalID; got != extID {
			t.Fatalf("external session changed on switch back to full-access: got %+v, want %+v", got, extID)
		}
		if lines := readLines(t, argsLog); len(lines) != 4 || lines[3] != "acp --dangerously-skip-permissions" {
			t.Fatalf("turn 3 args = %v; want fourth line with --dangerously-skip-permissions", lines)
		}
		if modes := readLines(t, filepath.Join(project, "selected-modes")); !slices.Equal(modes, []string{"auto"}) {
			t.Fatalf("turn 3 unexpectedly called session/set_mode: %v", modes)
		}
	})

	t.Run("does not duplicate user-provided bypass flag", func(t *testing.T) {
		t.Parallel()
		// Given an agy provider whose configured args already include --dangerously-skip-permissions.
		d := startDex(t, t.TempDir(), "")
		binDir := t.TempDir()
		argsLog := filepath.Join(binDir, "args.log")
		program := filepath.Join(binDir, "agy")
		if err := os.WriteFile(program, []byte(agyModeFixture(argsLog)), 0o700); err != nil {
			t.Fatal(err)
		}
		d.must(t, http.MethodPut, acpSettingsPath, map[string]any{
			"api": "acp", "command": program, "args": "acp --dangerously-skip-permissions", "models": []string{"default"},
		}, nil)
		project := t.TempDir()
		id := newMachineACPSession(t, d, "", project)

		// When a default Full access turn runs, the flag appears only once.
		d.send(t, id, "dedup")
		d.watch(t, id).until(t, "dedup reply", answered("new: dedup"))
		d.waitSettled(t, id)
		lines := readLines(t, argsLog)
		if len(lines) != 1 || strings.Count(lines[0], "--dangerously-skip-permissions") != 1 {
			t.Fatalf("turn args = %v; want a single --dangerously-skip-permissions", lines)
		}
	})

	t.Run("remote runner discovery and mode switching", func(t *testing.T) {
		t.Parallel()
		// Given agy installed on a connected Machine Runner.
		d := startDex(t, t.TempDir(), "")
		m := enrollMachine(t, d)
		argsLog := filepath.Join(m.state, "args.log")
		program := filepath.Join(m.state, "agy")
		if err := os.WriteFile(program, []byte(agyModeFixture(argsLog)), 0o700); err != nil {
			t.Fatal(err)
		}
		connectACPAgent(t, d, m, "agy-remote-host", m.state)

		// When Dex discovers the remote agy provider, Full access is injected without passing the bypass flag.
		saved := saveMachineACP(t, d, m, map[string]string{
			"api": "acp", "command": "agy", "args": "acp", "runnerId": m.envID,
		})
		if saved.AcpModes == nil || !slices.ContainsFunc(*saved.AcpModes, func(mode api.ACPMode) bool {
			return mode.ID == "full-access" && mode.Name == "Full access"
		}) {
			t.Fatalf("remote discovery modes missing Full access: %+v", saved.AcpModes)
		}
		if lines := readLines(t, argsLog); len(lines) != 1 || lines[0] != "acp" {
			t.Fatalf("remote discovery args = %v; want [acp]", lines)
		}

		// Then the default remote turn adds --dangerously-skip-permissions and switching to plan removes it while resuming.
		project := t.TempDir()
		id := newMachineACPSession(t, d, m.envID, project)
		d.send(t, id, "remote-1")
		d.watch(t, id).until(t, "remote turn 1", answered("new: remote-1"))
		d.waitSettled(t, id)
		extID := readAcpBinding(t, d, id).ExternalID
		if lines := readLines(t, argsLog); len(lines) != 2 || lines[1] != "acp --dangerously-skip-permissions" {
			t.Fatalf("remote turn 1 args = %v; want --dangerously-skip-permissions", lines)
		}
		if modes := readLines(t, filepath.Join(project, "selected-modes")); len(modes) != 0 {
			t.Fatalf("remote turn 1 unexpectedly called session/set_mode: %v", modes)
		}

		d.must(t, http.MethodPatch, sessionPath(id, "settings"), map[string]string{"acpMode": "plan"}, nil)
		d.send(t, id, "remote-2")
		d.watch(t, id).until(t, "remote turn 2", answered("loaded: remote-2"))
		d.waitSettled(t, id)
		if got := readAcpBinding(t, d, id).ExternalID; got != extID {
			t.Fatalf("remote external session changed on switch to plan: got %+v, want %+v", got, extID)
		}
		if lines := readLines(t, argsLog); len(lines) != 3 || lines[2] != "acp" {
			t.Fatalf("remote turn 2 args = %v; want acp without --dangerously-skip-permissions", lines)
		}
		if modes := readLines(t, filepath.Join(project, "selected-modes")); !slices.Equal(modes, []string{"plan"}) {
			t.Fatalf("remote turn 2 set_mode calls = %v; want [plan]", modes)
		}
	})
}

func TestUserSeesConfirmationWhenAcpCompactReturnsNoText(t *testing.T) {
	t.Parallel()
	// Given an agy ACP CLI that finishes /compact with usage_update and an empty end_turn (matching real agy acp),
	// and can also return explicit text when the CLI emits its own message.
	d := startDex(t, t.TempDir(), "")
	binDir := t.TempDir()
	argsLog := filepath.Join(binDir, "args.log")
	fixture := strings.Replace(agyModeFixture(argsLog),
		`      case "$text" in`,
		`      case "$text" in
        /compact|/compact\ keep*)
          update '{"sessionUpdate":"usage_update","used":4200,"size":1048576}'
          printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next"
          continue ;;
        /compact\ explicit)
          update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"CLI custom compact note"}}'
          printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next"
          continue ;;`, 1)
	program := filepath.Join(binDir, "agy")
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, acpSettingsPath, map[string]any{
		"api": "acp", "command": program, "args": "acp",
	}, nil)
	project := t.TempDir()
	id := newMachineACPSession(t, d, "", project)

	// When the user sends /compact and /compact with instructions and the CLI returns no text.
	d.send(t, id, "hello")
	d.watch(t, id).until(t, "initial turn", answered("new: hello"))
	d.waitSettled(t, id)

	lastAssistant := func() string {
		t.Helper()
		var page engine.History
		d.must(t, http.MethodGet, sessionPath(id, "history?before=9007199254740991"), nil, &page)
		for _, item := range slices.Backward(page.Items) {
			if item.Kind == "assistant" {
				return item.Text
			}
			if item.Kind == "user" {
				return ""
			}
		}
		return ""
	}

	d.send(t, id, "/compact")
	d.waitSettled(t, id)
	if got := lastAssistant(); got != "Context compacted." {
		t.Fatalf("after silent /compact, assistant reply = %q; want %q", got, "Context compacted.")
	}

	d.send(t, id, "/compact keep schema")
	d.waitSettled(t, id)
	if got := lastAssistant(); got != "Context compacted." {
		t.Fatalf("after silent /compact with args, assistant reply = %q; want %q", got, "Context compacted.")
	}

	// Then an explicit CLI reply for /compact is preserved without overriding it.
	d.send(t, id, "/compact explicit")
	d.waitSettled(t, id)
	if got := lastAssistant(); got != "CLI custom compact note" {
		t.Fatalf("after explicit /compact, assistant reply = %q; want %q", got, "CLI custom compact note")
	}
}
