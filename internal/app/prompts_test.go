package app_test

import (
	"encoding/json/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/session"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

const promptsPath = "/api/settings/prompts"

var promptToolNames = []string{"prompt_list", "prompt_read", "prompt_create", "prompt_update", "prompt_delete"}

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
	body["id"], body["body"] = prompt.ID, "Updated by CLI"
	requireCLIToolText(t, client, "prompt_update", body)
	if got := requireCLIToolText(t, client, "prompt_list", nil); !strings.Contains(got, prompt.ID) || strings.Contains(got, "Updated by CLI") {
		t.Fatalf("list = %q", got)
	}
	byID := map[string]any{"id": prompt.ID}
	if got := requireCLIToolText(t, client, "prompt_read", byID); !strings.Contains(got, "Updated by CLI") {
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
	read := "prompt_read " + taskJSON(t, map[string]string{"id": prompt.ID})
	taskToolJSON(t, d, main, "session_new", map[string]string{"title": "Child reading a Prompt", "message": read}, &child)
	childID, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	routine := d.createAutomation(t, "Automation reading a Prompt", read, "new", map[string]any{"kind": "daily", "time": "09:00"})
	started := d.runNow(t, routine.ID)
	run := settledRoutine(t, d, routine.ID, started.ID)
	conn := sessionDB(t, d)
	if got := waitDoneChildTurns(t, conn, childID, 1)[0].answer; !strings.HasPrefix(got, "tool: ") || !strings.Contains(got, prompt.Body) {
		t.Errorf("initial child input could not read the Prompt: %q", got)
	}
	if got := waitAnswer(t, d, run.ID); !strings.HasPrefix(got, "tool: ") || !strings.Contains(got, prompt.Body) {
		t.Errorf("Automation input could not read the Prompt: %q", got)
	}
	waitQuiet(t, conn)

	var nudge tasktools.TaskEntryInfo
	taskToolJSON(t, d, main, "task_post", map[string]string{"id": task.Key, "content": read}, &nudge)
	var taskAnswer string
	eventually(t, "Task timeline entry settles", func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT coalesce(answer, '') FROM submissions
			WHERE session_id = ? AND source = 'task' AND status = 'done' AND instr(content, 'timeline_entry') > 0`,
			task.ResponsibleSessionID).Scan(&taskAnswer)
		return err == nil, err
	})
	if !strings.HasPrefix(taskAnswer, "tool: ") || !strings.Contains(taskAnswer, prompt.Body) {
		t.Errorf("Task input could not read the Prompt: %q", taskAnswer)
	}
	waitQuiet(t, conn)

	// When each Session receives a Web message, it can manage Prompts.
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
			if got := taskTool(t, d, special.id, "prompt_list", map[string]string{}); !strings.Contains(got, created.ID) || strings.Contains(got, body) {
				t.Errorf("list = %q", got)
			}
			if got := taskTool(t, d, special.id, "prompt_read", map[string]string{"id": created.ID}); !strings.Contains(got, body) {
				t.Errorf("read = %q", got)
			}
			if got := taskTool(t, d, special.id, "prompt_delete", map[string]string{"id": created.ID}); !strings.Contains(got, `"status":"deleted"`) {
				t.Errorf("delete = %q", got)
			}
			d.must(t, http.MethodGet, promptsPath+"/"+created.ID, nil, nil, http.StatusNotFound)
		})
	}
	// Then the shared fixture remains after deleting the new Prompts.
	var list struct {
		Prompts []savedPrompt `json:"prompts"`
	}
	d.must(t, http.MethodGet, promptsPath, nil, &list)
	if len(list.Prompts) != 1 {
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

			// When the control change commits before the Prompt tools run.
			if _, err := conn.ExecContext(t.Context(), boundary.statement, turn); err != nil {
				t.Fatal(err)
			}
			for _, call := range []struct {
				name string
				args map[string]any
			}{
				{"prompt_list", nil},
				{"prompt_read", map[string]any{"id": prompt.ID}},
				{"prompt_delete", map[string]any{"id": prompt.ID}},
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

func TestUserDiscoversAndReadsPromptsFromTelegram(t *testing.T) {
	t.Parallel()
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)

	// Given a Prompt saved in the workspace.
	var prompt savedPrompt
	d.must(t, http.MethodPost, promptsPath, map[string]string{"name": "im-brief", "body": "Telegram library fixture"}, &prompt, http.StatusCreated)

	// When an authorized Telegram sender asks for the tool catalog and then reads the Prompt.
	d.setModel(t, "all-tools")
	f.message(1, 42, 7, "List tool names")
	names := strings.Split(f.next(t).Text, ",")
	for _, name := range promptToolNames {
		if !slices.Contains(names, name) {
			t.Errorf("Telegram catalog missing %s: %v", name, names)
		}
	}
	d.setModel(t, "tool")
	f.message(2, 42, 7, "prompt_read "+taskJSON(t, map[string]string{"id": prompt.ID}))
	if got := f.next(t).Text; !strings.Contains(got, prompt.Body) {
		t.Fatalf("Telegram read = %q", got)
	}
}
