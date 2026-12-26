package app_test

import (
	"encoding/json/v2"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/session"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

const promptsPath = "/api/settings/prompts"

type savedPrompt struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Body string `json:"body"`
}

func TestUserReusesSavedPromptsAcrossSettingsAndAgent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")

	// Given a Prompt saved in Settings.
	var prompt savedPrompt
	d.must(t, http.MethodPost, promptsPath, map[string]string{"name": "/Brief", "body": "Original body"}, &prompt, http.StatusCreated)
	if prompt.Name != "brief" || prompt.ID == "" {
		t.Fatalf("created Prompt = %+v", prompt)
	}
	for _, name := range []string{"BRIEF", "/clear", "NEW", "compact"} {
		d.must(t, http.MethodPost, promptsPath, map[string]string{"name": name, "body": "Conflict"}, nil, http.StatusConflict)
	}

	// When the Owner asks the Agent to find and edit it.
	id := d.newSession(t).ID
	list := taskTool(t, d, id, "prompt_list", map[string]string{})
	if !strings.Contains(list, "brief") || strings.Contains(list, "Original body") {
		t.Fatalf("Prompt list = %s", list)
	}
	if got := taskTool(t, d, id, "prompt_read", map[string]string{"id": prompt.ID}); !strings.Contains(got, "Original body") {
		t.Fatalf("read Prompt = %s", got)
	}
	if got := taskTool(t, d, id, "prompt_update", map[string]string{"id": prompt.ID, "name": "recap", "body": "/clear as text"}); !strings.Contains(got, "recap") {
		t.Fatalf("update Prompt = %s", got)
	}

	// Then Settings reads the same row, including after a restart.
	d.waitSettled(t, id)
	d.stop()
	d = startDex(t, dir, "")
	d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, &prompt)
	if prompt.Name != "recap" || prompt.Body != "/clear as text" {
		t.Fatalf("updated Prompt = %+v", prompt)
	}
	d.must(t, http.MethodPut, promptsPath+"/"+prompt.ID, map[string]any{
		"name": "brief", "body": "Stale edit", "expected": map[string]string{"name": "brief", "body": "Original body"},
	}, nil, http.StatusConflict)
	d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, &prompt)
	if prompt.Name != "recap" || prompt.Body != "/clear as text" {
		t.Fatalf("Prompt after stale PUT = %+v", prompt)
	}
	d.must(t, http.MethodDelete, promptsPath+"/"+prompt.ID, nil, nil, http.StatusNoContent)
	d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, nil, http.StatusNotFound)
}

func TestUserManagesPromptsThroughCLI(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	id := newMachineCLISession(t, d, "", project)
	turn := d.send(t, id, "Create, read, and delete the test Prompt")
	client := connectCLIMCP(t, awaitCLIMCP(t, project))

	var prompt savedPrompt
	body := map[string]any{"name": "cli-brief", "body": "CLI library text"}
	result := requireCLIToolText(t, client, "prompt_create", body)
	if err := json.Unmarshal([]byte(result), &prompt); err != nil || prompt.ID == "" {
		t.Fatalf("create = %q, %v", result, err)
	}
	d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, &prompt)
	body["id"], body["body"] = prompt.ID, "Updated in Settings"
	d.must(t, http.MethodPut, promptsPath+"/"+prompt.ID, body, nil)
	byID := map[string]any{"id": prompt.ID}
	if got := requireCLIToolText(t, client, "prompt_read", byID); !strings.Contains(got, "Updated in Settings") {
		t.Fatalf("read = %q", got)
	}
	requireCLIToolText(t, client, "prompt_delete", byID)
	d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, nil, http.StatusNotFound)
	finishCLIMCP(t, release, d, turn)
}

func TestUserSavesPromptsFromSpecialSessions(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	main := d.mainSession(t)
	var prompt savedPrompt
	d.must(t, http.MethodPost, promptsPath, map[string]string{"name": "protected", "body": "Private saved text"}, &prompt, http.StatusCreated)

	// Given the Owner has a Task delivery, a child, and an Automation Session.
	var task tasktools.TaskInfo
	taskToolJSON(t, d, main, "task_new", map[string]string{"title": "Scoped work", "status": "in_progress"}, &task)
	var child session.Ref
	taskToolJSON(t, d, main, "session_new", map[string]string{"title": "Child writing a Prompt", "message": "Start child"}, &child)
	childID, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	routine := d.createAutomation(t, "Automation writing a Prompt", "prompt_list {}", "new", map[string]any{"kind": "daily", "time": "09:00"})
	run := d.runNow(t, routine.ID)
	eventually(t, "Automation owns a Session", func() (bool, any) {
		for _, candidate := range d.runs(t, routine.ID) {
			if candidate.ID == run.ID && candidate.SessionID != 0 {
				run = candidate
				return true, run
			}
		}
		return false, run
	})
	waitQuiet(t, sessionDB(t, d))

	// When the Owner replies directly, the Session can create and update Prompts.
	for _, special := range []struct {
		name string
		id   int64
	}{{"Task", task.ResponsibleSessionID}, {"child", childID}, {"Automation", run.SessionID}} {
		t.Run(special.name, func(t *testing.T) {
			var created savedPrompt
			taskToolJSON(t, d, special.id, "prompt_create", map[string]string{
				"name": "saved-" + strings.ToLower(special.name), "body": "Created in " + special.name,
			}, &created)
			name, body := created.Name+"-updated", "Updated in "+special.name
			var updated savedPrompt
			taskToolJSON(t, d, special.id, "prompt_update", map[string]string{
				"id": created.ID, "name": name, "body": body,
			}, &updated)
			var stored savedPrompt
			d.must(t, http.MethodGet, promptsPath+"/"+created.ID, nil, &stored)
			if want := (savedPrompt{ID: created.ID, Name: name, Body: body}); stored != want || updated != want {
				t.Fatalf("update = %+v, Settings = %+v, want %+v", updated, stored, want)
			}
			if special.name == "child" {
				for _, rejected := range []struct {
					tool string
					args map[string]string
					want string
				}{
					{"prompt_create", map[string]string{"name": "invalid name", "body": "Text"}, "start with a letter or digit"},
					{"prompt_create", map[string]string{"name": name, "body": "Duplicate"}, "already exists"},
					{"prompt_update", map[string]string{"id": created.ID, "name": prompt.Name, "body": "Duplicate"}, "already exists"},
					{"prompt_update", map[string]string{"id": "missing", "name": name, "body": "Text"}, "saved Prompt not found"},
				} {
					got := taskTool(t, d, special.id, rejected.tool, rejected.args)
					if !strings.Contains(got, rejected.want) || strings.Contains(got, body) {
						t.Errorf("%s = %q, want %q without the stored body", rejected.tool, got, rejected.want)
					}
				}
				d.must(t, http.MethodGet, promptsPath+"/"+created.ID, nil, &stored)
				if stored != updated {
					t.Errorf("rejected update changed the Prompt to %+v", stored)
				}
			}
			// Then list, read, and delete still require a direct Owner message in Main or an ordinary Session.
			for _, operation := range []struct {
				name string
				args map[string]string
			}{
				{"list", map[string]string{}},
				{"read", map[string]string{"id": prompt.ID}},
				{"delete", map[string]string{"id": prompt.ID}},
			} {
				got := taskTool(t, d, special.id, "prompt_"+operation.name, operation.args)
				if !strings.Contains(got, "Prompt tools require a live direct Owner input") ||
					strings.Contains(got, prompt.Name) || strings.Contains(got, prompt.Body) {
					t.Fatalf("%s %s = %q", special.name, operation.name, got)
				}
			}
		})
	}
	// Then no denied operation changed the library.
	var list struct {
		Prompts []savedPrompt `json:"prompts"`
	}
	d.must(t, http.MethodGet, promptsPath, nil, &list)
	if len(list.Prompts) != 4 {
		t.Fatalf("list = %+v", list)
	}
	var row savedPrompt
	d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, &row)
	if row != prompt {
		t.Fatalf("stored Prompt = %+v", row)
	}
}

func TestUserPromptWritesRejectInactiveAndIsolatedInputs(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	conn := sessionDB(t, d)

	// Given an open CLI turn and a Prompt stored in the workspace.
	var prompt savedPrompt
	d.must(t, http.MethodPost, promptsPath, map[string]string{"name": "protected", "body": "Original body"}, &prompt, http.StatusCreated)

	for _, boundary := range []struct {
		name      string
		statement string
		want      string
	}{
		{"Stop", "UPDATE submissions SET stop_requested = 1 WHERE id = ?", "the source run is no longer active"},
		{"channel revocation", "UPDATE submissions SET channel_revoked = 1 WHERE id = ?", "channel input is not authorized"},
		{"Event isolation", "UPDATE sessions SET channel_key = 'event:prompt-fixture' WHERE id = (SELECT session_id FROM submissions WHERE id = ?)", "Event"},
	} {
		t.Run(boundary.name, func(t *testing.T) {
			project := t.TempDir()
			release := holdCLIMCP(t, project)
			id := newMachineCLISession(t, d, "", project)
			turn := d.send(t, id, "Try to save a Prompt")
			client := connectCLIMCP(t, awaitCLIMCP(t, project))

			// When the control change commits before either Prompt tool runs.
			if _, err := conn.ExecContext(t.Context(), boundary.statement, turn); err != nil {
				t.Fatal(err)
			}
			for _, call := range []struct {
				name string
				args map[string]any
			}{
				{"prompt_create", map[string]any{"name": "unexpected", "body": "Unexpected body"}},
				{"prompt_update", map[string]any{"id": prompt.ID, "name": "changed", "body": "Unexpected body"}},
			} {
				result := callCLITool(t, client, call.name, call.args)
				if got := cliMCPText(t, result); !result.IsError || !strings.Contains(got, boundary.want) || strings.Contains(got, prompt.Body) {
					t.Errorf("%s = %q, want %q without the stored body", call.name, got, boundary.want)
				}
			}

			// Then Settings reports the same library.
			var stored savedPrompt
			d.must(t, http.MethodGet, promptsPath+"/"+prompt.ID, nil, &stored)
			if stored != prompt {
				t.Errorf("stored Prompt = %+v, want %+v", stored, prompt)
			}
			var list struct {
				Prompts []savedPrompt `json:"prompts"`
			}
			d.must(t, http.MethodGet, promptsPath, nil, &list)
			if len(list.Prompts) != 1 {
				t.Errorf("list = %+v", list)
			}
			if _, err := release.WriteString("release\n"); err != nil {
				t.Fatal(err)
			}
			waitSettled(t, conn, turn)
		})
	}
}

func TestUserPromptWritesUseTheLiveInputWithoutOwnerAuthority(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	id := newMachineCLISession(t, d, "", project)
	turn := d.send(t, id, "Save a Prompt")
	client := connectCLIMCP(t, awaitCLIMCP(t, project))
	var original savedPrompt
	d.must(t, http.MethodPost, promptsPath, map[string]string{"name": "original", "body": "Original body"}, &original, http.StatusCreated)

	// Given the real tool catalog, set a non-Owner source on the isolated receipt to test
	// the write handlers independently of extension selection.
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), `UPDATE submissions SET source = 'automation' WHERE id = ?`, turn); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		name string
		id   string
		args map[string]any
	}{
		{"prompt_create", "", map[string]any{"name": "created", "body": "New body"}},
		{"prompt_update", original.ID, map[string]any{"id": original.ID, "name": "updated", "body": "Updated body"}},
	} {
		result := callCLITool(t, client, call.name, call.args)
		var saved savedPrompt
		got := cliMCPText(t, result)
		if err := json.Unmarshal([]byte(got), &saved); result.IsError || err != nil || saved.ID == "" {
			t.Errorf("%s = %q, want a saved Prompt", call.name, got)
			continue
		}
		if call.id != "" && saved.ID != call.id {
			t.Errorf("%s returned ID %q, want %q", call.name, saved.ID, call.id)
		}
		var stored savedPrompt
		d.must(t, http.MethodGet, promptsPath+"/"+saved.ID, nil, &stored)
		if stored != saved || saved.Name != call.args["name"] || saved.Body != call.args["body"] {
			t.Errorf("%s returned %+v and stored %+v", call.name, saved, stored)
		}
	}
	finishCLIMCP(t, release, d, turn)
}
