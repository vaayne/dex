package app_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
)

func TestUserCannotSplitTasksOrAddDependencies(t *testing.T) {
	t.Parallel()
	// Given a Task on the Board.
	d := startDex(t, t.TempDir(), "")
	const tasks = "/api/tasks"
	var task, other api.TaskSummary
	d.must(t, http.MethodPost, tasks, map[string]string{"title": "Release", "assigneeBotId": "default"}, &task, http.StatusCreated)
	d.must(t, http.MethodPost, tasks, map[string]string{"title": "Build", "assigneeBotId": "default"}, &other, http.StatusCreated)
	path := tasks + "/" + task.Key

	// When the Owner calls the removed split and dependency routes.
	d.must(t, http.MethodPost, path+"/split", map[string]string{"title": "Part"}, nil, http.StatusNotFound)
	d.must(t, http.MethodPost, path+"/dependencies", map[string]string{"dependsOn": other.Key}, nil, http.StatusNotFound)
	d.must(t, http.MethodDelete, path+"/dependencies/"+other.Key, nil, nil, http.StatusNotFound)

	// Then the Task detail has no subtask, parent, or dependency fields.
	var detail map[string]any
	d.must(t, http.MethodGet, path, nil, &detail)
	for _, field := range []string{"canSplit", "parentTask", "subtasks", "dependencies"} {
		if _, ok := detail[field]; ok {
			t.Fatalf("Task detail still has %q: %v", field, detail)
		}
	}
}

func TestUserDelegatesWorkWithoutGrantingChildBoardAccess(t *testing.T) {
	t.Parallel()
	// Given a Task input to delivery that starts a linked child on the faux tool model.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	const tasks = "/api/tasks"
	var task, unrelated api.TaskSummary
	d.must(t, http.MethodPost, tasks, map[string]string{"title": "Verify release", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	d.must(t, http.MethodPost, tasks, map[string]string{"title": "Unrelated work", "assigneeBotId": "default"}, &unrelated, http.StatusCreated)
	path := tasks + "/" + task.Key
	const note = "Child verified the release."
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", *task.ResponsibleSessionId), map[string]string{
		"id": uuid.NewV7().String(), "taskId": task.Id,
		"text": "session_new " + childJSON(t, map[string]any{
			"title": "Verify", "provider": "faux", "modelId": "tool",
			"message": "task_post " + childJSON(t, map[string]string{"id": task.Key, "content": note, "kind": "artifact"}),
		}),
	}, nil, http.StatusAccepted)

	// The child is linked for cancellation, not authorized to act on the Board.
	var detail api.TaskDetail
	eventually(t, "child linked to delivery", func() (bool, any) {
		d.must(t, http.MethodGet, path, nil, &detail)
		return len(detail.Sessions) == 2 && detail.Sessions[0].SessionId == *task.ResponsibleSessionId, detail.Sessions
	})
	child := detail.Sessions[1].SessionId
	w := d.watch(t, child)
	w.until(t, "child is idle", func(tr *transcript) bool { return !tr.running })

	// Neither the linked Task nor unrelated work is available to a child.
	check := func(tool, key, fragment string) {
		t.Helper()
		args := map[string]string{"id": key}
		if tool == "task_update" {
			args["status"] = "in_progress"
		}
		id := d.send(t, child, tool+" "+childJSON(t, args))
		w.until(t, "answer to "+id, func(tr *transcript) bool {
			if tr.running {
				return false
			}
			for i, item := range tr.items {
				if item.ID == id {
					for _, reply := range tr.items[i+1:] {
						if reply.Kind == "assistant" && strings.Contains(reply.Text, fragment) {
							return true
						}
					}
				}
			}
			return false
		})
	}
	check("task_read", task.Key, "not available")
	check("task_read", unrelated.Key, "not available")
	check("task_update", task.Key, "not available")
	d.must(t, http.MethodGet, path, nil, &detail)
	for _, entry := range detail.Entries {
		if entry.Content == note {
			t.Fatal("child posted directly to the Board")
		}
	}
	if detail.Task.Status != task.Status {
		t.Fatalf("child changed Task status to %s", detail.Task.Status)
	}
}
