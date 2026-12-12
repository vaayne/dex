package app_test

import (
	"fmt"
	"net/http"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
)

func TestUserAnswersQuestionsInIndependentTaskSessions(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	const tasks = "/api/tasks"

	ask := func(title string, text string) (api.TaskSummary, string) {
		t.Helper()
		var task api.TaskSummary
		d.must(t, http.MethodPost, tasks, map[string]string{"assigneeBotId": "default", "title": title, "status": "in_progress"}, &task, http.StatusCreated)
		path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", *task.ResponsibleSessionId)
		prompt := "ask_user " + taskJSON(t, map[string]any{"question": text, "options": []string{"Yes", "No"}})
		d.must(t, http.MethodPost, path, map[string]string{"id": uuid.NewV7().String(), "text": prompt, "taskId": task.Id}, nil, http.StatusAccepted)
		eventually(t, "question on Task", func() (bool, any) {
			var detail api.TaskDetail
			d.must(t, http.MethodGet, tasks+"/"+task.Id, nil, &detail)
			return len(detail.Questions) == 1, detail.Questions
		})
		var detail api.TaskDetail
		d.must(t, http.MethodGet, tasks+"/"+task.Id, nil, &detail)
		q := detail.Questions[0]
		if q.Text != text || q.Queued {
			t.Fatalf("%s: question %+v, expected no shared queue", title, q)
		}
		return task, q.Id
	}

	first, firstQuestion := ask("First", "First choice?")
	second, secondQuestion := ask("Second", "Second choice?")
	third, thirdQuestion := ask("Third", "Third choice?")
	d.setModel(t, "echo")

	d.answer(t, *second.ResponsibleSessionId, secondQuestion, "Yes", http.StatusAccepted)
	if current := d.question(t, *first.ResponsibleSessionId); current == nil || current.ID != firstQuestion {
		t.Fatalf("first question changed: %+v", current)
	}
	if current := d.question(t, *third.ResponsibleSessionId); current == nil || current.ID != thirdQuestion {
		t.Fatalf("third question changed: %+v", current)
	}
}
