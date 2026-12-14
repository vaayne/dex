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
	assertDetail := func(path, want string) {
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
		if err != nil || json.Unmarshal(raw, &result) != nil || reply.StatusCode != http.StatusOK || reply.Header.Get("Cache-Control") != "no-store" || len(result) != 1 || result["command"] != want {
			t.Fatalf("expected only the literal command with no-store; status %d cache %q keys %d body %s", reply.StatusCode, reply.Header.Get("Cache-Control"), len(result), raw)
		}
	}
	assertStatus := func(method, path string, want int) {
		t.Helper()
		if status, raw := d.call(t, method, path, nil); status != want {
			t.Fatalf("%s %s: %d %s; want %d", method, path, status, raw, want)
		}
	}
	stop := "/monitors/" + p.ID
	t.Logf("route=%s list=%d timer=%s", route+stop, session, monitor.ID)
	if st, raw := d.call(t, http.MethodGet, route+"/monitors/"+monitor.ID, nil); st != 200 {
		t.Logf("timer detail: %d %s", st, raw)
	}
	assertDetail(route+stop, command)
	assertDetail(route+"/monitors/"+monitor.ID, check)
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
