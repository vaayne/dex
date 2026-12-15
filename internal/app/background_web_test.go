package app_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/background"
)

func TestUserInspectsAndControlsOwnedSessionBackgroundWork(t *testing.T) {
	t.Parallel()
	// Given an unlabeled command whose command, output, and paths must not appear in lists.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	session := bgSession(t, d)
	other := bgSession(t, d)
	gate := filepath.Join(dir, "release")
	command := fmt.Sprintf("printf 'private-command-canary'; until test -f '%s'; do sleep 0.05; done", gate)
	p := bgStart(t, d, session, map[string]any{"command": command, "wake": "none"})
	var monitor bgInfo
	check := "printf '%s' '$DO_NOT_EXPAND_MONITOR_CANARY'"
	toolJSON(t, callSessionTool(t, d, session, "monitor_create", map[string]any{"delaySeconds": 3600, "prompt": "Check later", "command": check}), &monitor)
	base := func(bot string, id int64) string { return fmt.Sprintf("/api/bots/%s/sessions/%d", bot, id) }
	route := base("default", session)
	type overview struct {
		ID    string `json:"id"`
		State string `json:"state"`
		Exit  *int   `json:"exitStatus"`
	}
	read := func() []overview {
		t.Helper()
		status, raw := d.call(t, http.MethodGet, route+"/monitors", nil)
		if status != http.StatusOK {
			t.Fatalf("session Monitor list: %d %s", status, raw)
		}
		for _, secret := range []string{"private-command-canary", "DO_NOT_EXPAND_MONITOR_CANARY", dir, `"label"`, `"command"`, `"outputFile"`, `"cwd"`} {
			if strings.Contains(raw, secret) {
				t.Fatalf("unsafe Monitor overview includes %q", secret)
			}
		}
		var out struct {
			Monitors []overview `json:"monitors"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out.Monitors
	}
	// When the Owner reads the overview, then the record is active and has no exit code yet.
	if got := read(); len(got) != 2 || got[1].ID != monitor.ID || got[0].ID != p.ID || got[0].State != "running" || got[0].Exit != nil {
		t.Fatalf("running: %+v", got)
	}
	assertDetail := func(path, want string, allowOutput bool) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, d.srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := d.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer reply.Body.Close()
		raw, err := io.ReadAll(reply.Body)
		var result map[string]string
		if err != nil || json.Unmarshal(raw, &result) != nil || reply.StatusCode != http.StatusOK || reply.Header.Get("Cache-Control") != "no-store" || result["command"] != want {
			t.Fatalf("expected literal command with no-store; status %d cache %q body %s", reply.StatusCode, reply.Header.Get("Cache-Control"), raw)
		}
		if !allowOutput && len(result) != 1 {
			t.Fatalf("expected only command key; got %v", result)
		}
		for k := range result {
			if k != "command" && (!allowOutput || k != "output") {
				t.Fatalf("unexpected key %q in detail response: %v", k, result)
			}
		}
	}
	assertStatus := func(method, path string, want int) {
		t.Helper()
		if status, raw := d.call(t, method, path, nil); status != want {
			t.Fatalf("%s %s: %d %s; want %d", method, path, status, raw, want)
		}
	}
	stop := "/monitors/" + p.ID
	assertDetail(route+stop, command, true)
	assertDetail(route+"/monitors/"+monitor.ID, check, false)
	var bot struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots", map[string]any{"name": "Other background bot"}, &bot, http.StatusCreated)
	for _, wrong := range []string{base("default", other), base(bot.ID, session)} {
		assertStatus(http.MethodGet, wrong+stop, http.StatusNotFound)
		assertStatus(http.MethodDelete, wrong+stop, http.StatusNotFound)
		assertStatus(http.MethodGet, wrong+"/monitors/"+monitor.ID, http.StatusNotFound)
		assertStatus(http.MethodDelete, wrong+"/monitors/"+monitor.ID, http.StatusNotFound)
	}
	assertStatus(http.MethodGet, base(bot.ID, session)+"/monitors", http.StatusNotFound)
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, map[string]any{"name": "Read-only work", "prompt": "read-only", "session": "new", "timeZone": "UTC", "schedule": map[string]any{"kind": "daily", "time": "09:00"}}, &routine, http.StatusCreated)
	run := d.runNow(t, routine.ID)
	readonly := base("default", run.SessionID)
	assertStatus(http.MethodGet, readonly+"/monitors", http.StatusOK)
	assertStatus(http.MethodGet, readonly+stop, http.StatusForbidden)
	assertStatus(http.MethodDelete, readonly+stop, http.StatusForbidden)
	assertStatus(http.MethodGet, readonly+"/monitors/"+monitor.ID, http.StatusForbidden)
	assertStatus(http.MethodDelete, readonly+"/monitors/"+monitor.ID, http.StatusForbidden)
	// When the Process exits before Stop arrives, then the response retains the actual zero exit.
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Process exits", func() (bool, any) { got := read(); return len(got) == 2 && got[1].State == "exited", got })
	var result overview
	d.must(t, http.MethodDelete, route+stop, nil, &result, http.StatusOK)
	if result.State != "exited" || result.Exit == nil || *result.Exit != 0 {
		t.Fatalf("natural exit won the race: %+v", result)
	}
	// An active command can be stopped, and an unknown one must not be stopped.
	again := bgStart(t, d, session, map[string]any{"command": "exec sleep 60", "wake": "none"})
	status, raw := d.call(t, http.MethodDelete, route+"/monitors/"+again.ID, nil)
	if status != http.StatusOK || strings.Contains(raw, "sleep") || json.Unmarshal([]byte(raw), &result) != nil || result.State != "stopped" {
		t.Fatalf("stop: %d %s", status, raw)
	}
	conn := controlWriteDB(t, dir)
	if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET state = 'unknown', exit_status = NULL, ended_at = NULL WHERE id = ?`, strings.TrimPrefix(again.ID, "command-")); err != nil {
		t.Fatal(err)
	}
	assertStatus(http.MethodDelete, route+"/monitors/"+again.ID, http.StatusConflict)
	assertStatus(http.MethodDelete, route+"/monitors/"+monitor.ID, http.StatusOK)
	if got := read(); len(got) != 3 {
		t.Fatalf("recent and unknown: %+v", got)
	}
}

func TestUserSeesExplicitMonitorLabelAndMaskedLiveOutput(t *testing.T) {
	t.Parallel()
	// Given a Bot with a Vault secret and a labeled background process that prints it.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	session := bgSession(t, d)
	const secretVal = "super-secret-live-token-98765"
	saveVault(t, d, "default", "agent", "LIVE_SECRET", secretVal)
	d.applied(t)

	gate := filepath.Join(dir, "done.gate")
	cmd := fmt.Sprintf("printf 'step-1 %%s\\n' \"$LIVE_SECRET\"; until test -f '%s'; do sleep 0.05; done; printf 'step-2 %%s\\n' \"$LIVE_SECRET\"", gate)
	labeled := bgStart(t, d, session, map[string]any{
		"command": cmd,
		"wake":    "none",
		"label":   "  Run   unit\ntests  ",
		"vault":   true,
	})
	// Also start an unlabeled process and simulate a legacy row whose label equals CutLabel(command).
	legacyCmd := "printf 'legacy-secret-cmd-canary'; exec sleep 60"
	legacy := bgStart(t, d, session, map[string]any{"command": legacyCmd, "wake": "none"})
	conn := controlWriteDB(t, dir)
	if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET label = ? WHERE id = ?`, background.CutLabel(legacyCmd), strings.TrimPrefix(legacy.ID, "command-")); err != nil {
		t.Fatal(err)
	}

	route := fmt.Sprintf("/api/bots/default/sessions/%d/monitors", session)

	// When the Owner lists monitors.
	status, raw := d.call(t, http.MethodGet, route, nil)
	if status != http.StatusOK {
		t.Fatalf("list monitors: %d %s", status, raw)
	}
	if strings.Contains(raw, "legacy-secret-cmd-canary") || strings.Contains(raw, secretVal) {
		t.Fatalf("monitor list leaked command or secret: %s", raw)
	}
	var list struct {
		Monitors []struct {
			ID    string  `json:"id"`
			Label *string `json:"label"`
		} `json:"monitors"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]*string, len(list.Monitors))
	for _, m := range list.Monitors {
		byID[m.ID] = m.Label
	}
	// Then the explicitly labeled monitor exposes a single-line folded label, while the legacy fallback row exposes none.
	if byID[labeled.ID] == nil || *byID[labeled.ID] != "Run unit tests" {
		t.Fatalf("labeled monitor label = %v, want %q", byID[labeled.ID], "Run unit tests")
	}
	if byID[legacy.ID] != nil {
		t.Fatalf("legacy auto-cut label leaked: %q", *byID[legacy.ID])
	}

	// When the Owner inspects the running process detail, live output is returned and Vault secrets are masked.
	detailURL := route + "/" + labeled.ID
	eventually(t, "masked live output while running", func() (bool, any) {
		st, body := d.call(t, http.MethodGet, detailURL, nil)
		if st != http.StatusOK {
			return false, fmt.Sprintf("%d %s", st, body)
		}
		if strings.Contains(body, secretVal) {
			t.Fatalf("live output leaked unmasked secret: %s", body)
		}
		var detail struct {
			Command string `json:"command"`
			Output  string `json:"output"`
		}
		if err := json.Unmarshal([]byte(body), &detail); err != nil {
			return false, err.Error()
		}
		return detail.Command == cmd && strings.Contains(detail.Output, "step-1 [vault:LIVE_SECRET]"), detail
	})

	// When the process exits, detail output still masks the Vault secret from the output file.
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "masked output after exit", func() (bool, any) {
		st, body := d.call(t, http.MethodGet, detailURL, nil)
		if st != http.StatusOK {
			return false, fmt.Sprintf("%d %s", st, body)
		}
		if strings.Contains(body, secretVal) {
			t.Fatalf("post-exit output leaked unmasked secret: %s", body)
		}
		var detail struct {
			Output string `json:"output"`
		}
		_ = json.Unmarshal([]byte(body), &detail)
		return strings.Contains(detail.Output, "step-2 [vault:LIVE_SECRET]"), detail
	})
}
