package app_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/dbtest"
)

func TestUserCannotDeleteBotWithAssignedTasks(t *testing.T) {
	t.Parallel()
	// Given a Task that belongs to a second bot.
	d := startDex(t, t.TempDir(), "")
	coder := d.createCoder(t)
	const tasks = "/api/tasks"
	var task api.TaskSummary
	d.must(t, http.MethodPost, tasks, map[string]string{"assigneeBotId": coder.ID, "title": "Fix sign-in"}, &task, http.StatusCreated)
	path := tasks + "/" + task.Key

	// When the Owner reads the global list, the new Task is visible.
	// Deletion must identify the Task that blocks it.
	visible := func() bool {
		var list api.TaskList
		d.must(t, http.MethodGet, "/api/tasks?includeClosed=true", nil, &list)
		return slices.ContainsFunc(list.Tasks, func(item api.TaskSummary) bool { return item.Id == task.Id })
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Status != api.TaskStatusReady || detail.Task.AssigneeBotId != coder.ID || len(detail.Entries) != 1 || !visible() {
		t.Fatalf("expected a ready Task of the second Bot, got %+v", detail)
	}
	err := dbtest.DeleteBot(t.Context(), sessionDB(t, d), coder.ID)
	if !errors.Is(err, db.ErrBotBusy) || !strings.Contains(err.Error(), task.Key) || !visible() {
		t.Fatalf("delete with dependent Task: %v", err)
	}
}
