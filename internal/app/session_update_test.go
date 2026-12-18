package app_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/session"
	tasktools "github.com/recally-io/dex/internal/task/tools"
)

func TestUserUpdatesSessionOverridesWithinItsScope(t *testing.T) {
	t.Parallel()
	// Given a Session with no overrides.
	d := startDex(t, t.TempDir(), "")
	id := d.newSession(t).ID
	dir := t.TempDir()
	update := func(caller int64, args map[string]string, wantError string, want ...string) {
		t.Helper()
		got := taskTool(t, d, caller, "session_update", args)
		if wantError == "" && !strings.HasPrefix(got, "tool: ") ||
			wantError != "" && (!strings.HasPrefix(got, "tool error:") || !strings.Contains(got, wantError)) {
			t.Fatalf("session_update %v: %s", args, got)
		}
		for _, field := range want {
			if !strings.Contains(got, field) {
				t.Errorf("session_update %v missing %s: %s", args, field, got)
			}
		}
	}
	assertSettings := func(target int64, want session.Settings) {
		t.Helper()
		var got struct {
			Settings session.Settings `json:"settings"`
		}
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", target), nil, &got)
		if got.Settings != want {
			t.Fatalf("session %d overrides = %+v, want %+v", target, got.Settings, want)
		}
	}
	update(id, map[string]string{}, "supply at least one")
	// When the Session changes model and project settings, the API reports the overrides.
	update(id, map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "high", "cwd": dir}, "", `"provider":"faux"`, `"modelId":"tool"`, `"thinkingLevel":"high"`)
	assertSettings(id, session.Settings{Provider: "faux", ModelID: "tool", ThinkingLevel: "high"})
	update(id, map[string]string{"modelId": "missing", "cwd": ""}, "no model")
	assertProject(t, d, id, dir)
	update(id, map[string]string{"modelId": "tool-report-fail"}, "", `"provider":"faux"`, `"modelId":"tool-report-fail"`, `"thinkingLevel":""`)
	assertSettings(id, session.Settings{Provider: "faux", ModelID: "tool-report-fail"})
	assertProject(t, d, id, dir)
	update(id, map[string]string{"provider": "", "modelId": "", "thinkingLevel": "", "cwd": ""}, "", `"provider":"faux"`, `"modelId":"tool"`)
	assertSettings(id, session.Settings{})
	assertProject(t, d, id, "")

	// Then only the current Session, its direct child, or a managed delivery can change.
	var child session.Ref
	taskToolJSON(t, d, id, "session_new", map[string]string{"title": "Child", "message": "Hello", "provider": "faux", "modelId": "echo"}, &child)
	update(id, map[string]string{"session": child.ID, "cwd": dir}, "", `"provider":"faux"`, `"modelId":"echo"`)
	childID, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	assertProject(t, d, childID, dir)
	other := d.newSession(t).ID
	update(id, map[string]string{"session": fmt.Sprint(other), "cwd": dir}, "not found")
	assertProject(t, d, other, "")

	main := d.mainSession(t)
	var task tasktools.TaskInfo
	taskToolJSON(t, d, main, "task_new", map[string]string{"title": "Delivery", "status": "in_progress"}, &task)
	update(id, map[string]string{"session": fmt.Sprint(task.ResponsibleSessionID), "cwd": dir}, "not found")
	update(main, map[string]string{"session": fmt.Sprint(task.ResponsibleSessionID), "cwd": dir}, "")
	assertProject(t, d, task.ResponsibleSessionID, dir)
}
