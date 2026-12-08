package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

func TestUserSelectsAcpModeOrUsesAutomaticPreference(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, modes, selected, want string
		v1                          bool
	}{
		{"auto before bypass", "review bypass bypassPermissions auto", "", "auto", false},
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
