package app_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	tasktools "github.com/vaayne/dex/internal/task/tools"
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

func TestUserChildCanUseTaskToolsWithoutClosingDelivery(t *testing.T) {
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
		"id": uuid.NewV7().String(),
		"text": "session_new " + childJSON(t, map[string]any{
			"title": "Verify", "provider": "faux", "modelId": "tool",
			"message": "task_post " + childJSON(t, map[string]string{"id": task.Key, "content": note, "kind": "artifact"}),
		}),
	}, nil, http.StatusAccepted)

	// The linked child can post its evidence directly to the Board.
	var detail api.TaskDetail
	eventually(t, "child linked to delivery", func() (bool, any) {
		d.must(t, http.MethodGet, path, nil, &detail)
		return len(detail.Sessions) == 2 && detail.Sessions[0].SessionId == *task.ResponsibleSessionId, detail.Sessions
	})
	child := detail.Sessions[1].SessionId
	w := d.watch(t, child)
	w.until(t, "child tool reply", func(tr *transcript) bool {
		return !tr.running && len(assistantTexts(tr)) > 0
	})
	d.must(t, http.MethodGet, path, nil, &detail)
	found := false
	for _, entry := range detail.Entries {
		found = found || entry.Content == note && entry.ActorKind == "bot"
	}
	if !found {
		t.Fatalf("child did not post evidence to the Board: %q", assistantTexts(&w.tr))
	}

	var read tasktools.TaskDetail
	taskToolJSON(t, d, child, "task_read", map[string]string{"id": unrelated.Key}, &read)
	if read.ID != unrelated.Id {
		t.Fatalf("child task_read = %+v", read)
	}
	taskToolJSON(t, d, child, "task_update", map[string]string{"id": unrelated.Key, "title": "Related after verification"}, &read)
	if read.Title != "Related after verification" {
		t.Fatalf("child task_update = %+v", read)
	}
	for _, status := range []string{"done", "in_review"} {
		if got := taskTool(t, d, child, "task_update", map[string]string{
			"id": task.Key, "status": status, "result": note,
		}); !strings.Contains(got, "task action not allowed") {
			t.Errorf("child task_update(%s) = %s; want forbidden", status, got)
		}
	}
}
