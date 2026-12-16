package app_test

import (
	"fmt"
	"net/http"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	tasktools "github.com/recally-io/dex/internal/task/tools"
)

func TestUserTracksSessionsFromTwoBotsOnOneTask(t *testing.T) {
	t.Parallel()
	// Given a Task owned by the default Bot and a second Bot.
	d := startDex(t, t.TempDir(), "")
	coder := d.createCoder(t)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Ship login", "status": "in_progress"}, &task, http.StatusCreated)
	path := "/api/tasks/" + task.Id
	var detail api.TaskDetail
	d.setModel(t, "tool")
	// When Task inputs start a child in each Bot.
	start := func(title, bot string) string {
		t.Helper()
		d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", *task.ResponsibleSessionId), map[string]string{
			"id": uuid.NewV7().String(), "text": "session_new " + taskJSON(t, map[string]string{
				"title": title, "bot": bot, "message": "Work on login", "provider": "faux", "modelId": "echo",
			}),
		}, nil, http.StatusAccepted)
		conn := sessionDB(t, d)
		turn := waitExecution(t, conn, *task.ResponsibleSessionId, title, "done")
		eventually(t, "the child result settles in delivery", func() (bool, any) {
			var status string
			err := conn.QueryRowContext(t.Context(), `SELECT status FROM submissions WHERE id = ?`, turn.ResultID).Scan(&status)
			return err == nil && status != "pending", fmt.Sprintf("status=%s err=%v", status, err)
		})
		return turn.ID
	}
	start("Implement login", "")
	start("Review login", "Coder")

	// Then the Board keeps the delivery session and both child links in link order.
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Sessions) != 3 {
		t.Fatalf("Board must show delivery and both child sessions: %+v", detail.Sessions)
	}
	delivery, first, second := detail.Sessions[0], detail.Sessions[1], detail.Sessions[2]
	if delivery.SessionId != *task.ResponsibleSessionId || delivery.LinkedAt == 0 ||
		first.BotId != "default" || first.Title != "Implement login" || first.LinkedAt == 0 ||
		second.BotId != coder.ID || second.BotName != "Coder" || second.Title != "Review login" || second.LinkedAt == 0 {
		t.Fatalf("unexpected session links: %+v", detail.Sessions)
	}

	// Starting a third child automatically links it without manual task_update session linking.
	child := start("Check login", "Coder")
	var tool tasktools.TaskDetail
	taskToolJSON(t, d, *task.ResponsibleSessionId, "task_read", map[string]string{"id": task.Id}, &tool)
	if len(tool.Sessions) != 4 || tool.Sessions[3].ID != child ||
		tool.Sessions[3].BotID != coder.ID || tool.Sessions[3].BotName != "Coder" {
		t.Fatalf("task_read must show delivery and all three child links: read=%+v", tool.Sessions)
	}
}
