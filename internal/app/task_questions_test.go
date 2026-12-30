package app_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
)

func TestUserAnswersQuestionsInIndependentTaskSessions(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	const tasks = "/api/tasks"
	var p bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Atlas"}, &p, 201)

	ask := func(title, text, projectID string) (api.TaskSummary, string) {
		t.Helper()
		var task api.TaskSummary
		d.must(t, http.MethodPost, tasks, map[string]string{"projectId": projectID, "assigneeBotId": "default", "title": title, "status": "in_progress"}, &task, http.StatusCreated)
		path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", *task.ResponsibleSessionId)
		prompt := "ask_user " + taskJSON(t, map[string]any{"question": text, "options": []string{"Yes", "No"}})
		d.must(t, http.MethodPost, path, map[string]string{"id": uuid.NewV7().String(), "text": prompt}, nil, http.StatusAccepted)
		eventually(t, "question on Task", func() (bool, any) {
			var detail api.TaskDetail
			d.must(t, http.MethodGet, tasks+"/"+task.Id, nil, &detail)
			return len(detail.Questions) == 1, detail.Questions
		})
		var detail api.TaskDetail
		d.must(t, http.MethodGet, tasks+"/"+task.Id, nil, &detail)
		q := detail.Questions[0]
		if q.Text != text {
			t.Fatalf("%s: question %+v", title, q)
		}
		return task, q.Id
	}

	first, firstQuestion := ask("First", "First choice?", "")
	second, secondQuestion := ask("Second", "Second choice?", p.ID)
	third, thirdQuestion := ask("Third", "Third choice?", "")
	chat := *second.ResponsibleSessionId
	d.awaitIdle(t, chat)

	d.setModel(t, "echo")
	d.must(t, http.MethodPost, tasks+"/"+second.Key+"/entries", map[string]string{"content": "Yes", "answersQuestionId": secondQuestion}, nil, http.StatusCreated)
	d.watch(t, chat).until(t, "Timeline answer wakes only the matching Task Session", answeredWith(`"Title":"Second"`))
	var detail api.TaskDetail
	d.must(t, http.MethodGet, tasks+"/"+second.Id, nil, &detail)
	if len(detail.Questions) != 0 || !slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "Yes" }) {
		t.Fatalf("answer missing or question still open on second Task: %+v", detail)
	}
	if current := d.question(t, *first.ResponsibleSessionId); current == nil || current.ID != firstQuestion {
		t.Fatalf("first question changed: %+v", current)
	}
	if current := d.question(t, *third.ResponsibleSessionId); current == nil || current.ID != thirdQuestion {
		t.Fatalf("third question changed: %+v", current)
	}
}
