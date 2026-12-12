package app_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
)

func TestUserSendsTaskContextOnceToDeliverySession(t *testing.T) {
	t.Parallel()
	// Given two Tasks with isolated delivery Sessions.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	const tasks = "/api/tasks"
	var first, second api.TaskSummary
	d.must(t, http.MethodPost, tasks, map[string]string{"assigneeBotId": "default", "title": "Login", "status": "in_progress"}, &first, http.StatusCreated)
	d.must(t, http.MethodPost, tasks, map[string]string{"assigneeBotId": "default", "title": "Logout", "status": "in_progress"}, &second, http.StatusCreated)

	// When the owner sends an input and retries it, delivery sees the selected Task once.
	path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", *first.ResponsibleSessionId)
	input := map[string]string{"id": uuid.NewV7().String(), "text": "Check the sign-in flow", "taskId": first.Key}
	d.must(t, http.MethodPost, path, input, nil, http.StatusAccepted)
	input["taskId"] = first.Id
	d.must(t, http.MethodPost, path, input, nil, http.StatusAccepted)
	d.watch(t, *first.ResponsibleSessionId).until(t, "delivery gets Task context without changing the owner text", func(tr *transcript) bool {
		return answeredWith(`"Title":"Login"`)(tr) && slices.ContainsFunc(tr.items, func(i item) bool {
			return i.Kind == "user" && i.Text == input["text"]
		})
	})
	input["taskId"] = second.Id
	d.must(t, http.MethodPost, path, input, nil, http.StatusConflict)

	// Then only the selected Task has a timeline entry.
	var detail api.TaskDetail
	d.must(t, http.MethodGet, tasks+"/"+first.Id, nil, &detail)
	if count(t, sessionDB(t, d), `SELECT count(*) FROM task_entries WHERE task_id = ? AND content = ?`, first.Id, "Check the sign-in flow") != 1 {
		t.Fatalf("unexpected Task entries: %+v", detail.Entries)
	}
	d.must(t, http.MethodGet, tasks+"/"+second.Id, nil, &detail)
	if slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "Check the sign-in flow" }) {
		t.Fatalf("the other Task got entries: %+v", detail.Entries)
	}
}

func TestUserAnswersQuestionForItsOriginalTask(t *testing.T) {
	t.Parallel()
	// Given a question from the first Task’s delivery Session.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	const tasks = "/api/tasks"
	var first, second api.TaskSummary
	d.must(t, http.MethodPost, tasks, map[string]string{"assigneeBotId": "default", "title": "Banner", "status": "in_progress"}, &first, http.StatusCreated)
	d.must(t, http.MethodPost, tasks, map[string]string{"assigneeBotId": "default", "title": "Unrelated", "status": "in_progress"}, &second, http.StatusCreated)
	path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", *first.ResponsibleSessionId)
	d.must(t, http.MethodPost, path, map[string]string{"id": uuid.NewV7().String(), "text": askJSON, "taskId": first.Id}, nil, http.StatusAccepted)
	question := d.awaitQuestion(t, *first.ResponsibleSessionId, "open")
	d.awaitIdle(t, *first.ResponsibleSessionId)

	// When the owner selects the wrong Task, the answer is not accepted.
	d.must(t, http.MethodPost, path, map[string]string{"id": uuid.NewV7().String(), "text": "Investigate only", "answersQuestionId": question.ID, "taskId": second.Id}, nil, http.StatusConflict)
	if current := d.question(t, *first.ResponsibleSessionId); current == nil || current.ID != question.ID || current.Status != "open" {
		t.Fatalf("expected the same open question, got %+v", current)
	}

	// Then the question alone routes the answer to its original Task.
	d.setModel(t, "echo")
	d.answer(t, *first.ResponsibleSessionId, question.ID, "Investigate only", http.StatusAccepted)
	d.watch(t, *first.ResponsibleSessionId).until(t, "delivery receives the Task of the question", answeredWith(`"Title":"Banner"`))
	var detail api.TaskDetail
	d.must(t, http.MethodGet, tasks+"/"+first.Id, nil, &detail)
	if !slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "Investigate only" }) {
		t.Fatalf("unexpected Task entries: %+v", detail.Entries)
	}
}
