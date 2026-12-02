package app_test

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

// The Hook rejects a Task change with "fail" in its content.
const (
	hookPluginManifest = `{"apiVersion":1,"name":"audit","version":"1","config":{"schema":{"type":"object"},"secrets":[]},
"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}},"hooks":["task.changed"]}`
	hookPluginScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { "task.changed"(r) { if (r.entry.content.includes("fail")) throw new Error("rejected"); } },
};`
)

func installHookPlugin(t *testing.T, d *dex) {
	t.Helper()
	in := api.PluginPackageInput{Package: new(zipForPluginTest(t, hookPluginManifest, hookPluginScript, false))}
	var preview struct {
		Digest      string         `json:"digest"`
		Permissions map[string]any `json:"permissions"`
	}
	d.must(t, http.MethodPost, pluginSettings+"/inspect", in, &preview)
	// The Owner confirms the Hook with the other permissions.
	if hooks, _ := preview.Permissions["hooks"].([]any); !slices.Equal(hooks, []any{"task.changed"}) {
		t.Fatalf("the Owner must confirm the Hook: %+v", preview.Permissions)
	}
	unconfirmed := maps.Clone(preview.Permissions)
	unconfirmed["hooks"] = []string{}
	if status, raw := d.call(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, unconfirmed))}); status != http.StatusConflict {
		t.Fatalf("an unconfirmed Hook must fail the install: %d %s", status, raw)
	}
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, preview.Permissions))}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/audit/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
}

func hookState(t *testing.T, d *dex) api.PluginHookState {
	t.Helper()
	var list api.PluginList
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	for _, p := range list.Installed {
		if p.Manifest.Name == "audit" && p.Hook != nil {
			return *p.Hook
		}
	}
	t.Fatalf("no Hook state: %+v", list.Installed)
	return api.PluginHookState{}
}

// waitHook polls the Owner's view of the Hook. The deadline is shorter than the Hook safety check,
// so a pass shows that the Task commit woke the Hook.
func waitHook(t *testing.T, d *dex, what string, ok func(api.PluginHookState) bool) api.PluginHookState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := hookState(t, d)
		if ok(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: last Hook state %+v", what, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUserTaskChangedHookRunsAfterCommitAndContinuesAfterARestart(t *testing.T) {
	t.Parallel()
	cfg := app.Config{DataDir: t.TempDir(), PluginHookRetry: time.Hour}
	d := startDexWith(t, cfg)

	// Given an enabled Hook and a Task.
	installHookPlugin(t, d)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Ship"}, &task, http.StatusCreated)
	post := func(content string) int64 {
		var entry api.TaskEntry
		d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": content}, &entry, http.StatusCreated)
		return entry.Id
	}

	// When the Owner posts a Task note, the Hook gets it after the commit.
	one := post("one")
	waitHook(t, d, "the first change", func(s api.PluginHookState) bool { return s.EntryId == one })

	// When a change fails, the later change waits behind it.
	failing := post("fail")
	after := post("after")
	waitHook(t, d, "one failure", func(s api.PluginHookState) bool { return s.Failures == 1 })
	if got := hookState(t, d); got.EntryId != one || !strings.Contains(got.LastError, fmt.Sprint(failing)) {
		t.Fatalf("the failed change must hold the later one: %+v", got)
	}

	// When Dex restarts with short retries.
	d.stop()
	cfg.PluginHookRetry = 10 * time.Millisecond
	d = startDexWith(t, cfg)

	// Then the Hook continues from its saved place and attempt count. It skips the failed change
	// after ten failures in total and delivers the later one.
	got := waitHook(t, d, "the later change", func(s api.PluginHookState) bool { return s.EntryId == after })
	if !strings.Contains(got.LastError, fmt.Sprintf("Skipped Task change %d after 10 failed attempts", failing)) {
		t.Fatalf("the skip must leave a diagnostic: %+v", got)
	}
}

func TestUserReenabledHookContinuesFromItsSavedPlaceAfterARestart(t *testing.T) {
	t.Parallel()
	cfg := app.Config{DataDir: t.TempDir(), PluginHookRetry: time.Hour}
	d := startDexWith(t, cfg)

	// Given a Task change before the install, and an enabled Hook that got a later change.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Ship"}, &task, http.StatusCreated)
	post := func(content string) int64 {
		var entry api.TaskEntry
		d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": content}, &entry, http.StatusCreated)
		return entry.Id
	}
	post("fail: before the install")
	installHookPlugin(t, d)
	one := post("one")
	waitHook(t, d, "the first change", func(s api.PluginHookState) bool { return s.EntryId == one && s.Failures == 0 })

	// When the Owner disables the plugin, Task changes commit, and Dex restarts.
	d.must(t, http.MethodPut, pluginSettings+"/audit/enabled", map[string]bool{"enabled": false}, nil, http.StatusNoContent)
	failing := post("fail: while disabled")
	post("after")
	d.stop()
	d = startDexWith(t, cfg)
	if got := hookState(t, d); got.EntryId != one || got.Failures != 0 {
		t.Fatalf("a disabled Hook got a call: %+v", got)
	}

	// Then the enable continues at the first change from while the plugin was disabled.
	d.must(t, http.MethodPut, pluginSettings+"/audit/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	got := waitHook(t, d, "the change from while the plugin was disabled", func(s api.PluginHookState) bool { return s.Failures == 1 })
	if got.EntryId != one || !strings.Contains(got.LastError, fmt.Sprint(failing)) {
		t.Fatalf("the enable must continue at change %d: %+v", failing, got)
	}
}
