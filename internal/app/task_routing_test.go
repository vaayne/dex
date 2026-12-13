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

	// Ordinary follow-ups stay in the transcript; an explicit Board input is recorded once.
	d.must(t, http.MethodPost, path, map[string]string{"id": uuid.NewV7().String(), "text": "Just checking in"}, nil, http.StatusAccepted)
	d.watch(t, *first.ResponsibleSessionId).until(t, "follow-up in Session", func(tr *transcript) bool {
		return slices.ContainsFunc(tr.items, func(i item) bool { return i.Kind == "user" && i.Text == "Just checking in" })
	})
	var detail api.TaskDetail
	d.must(t, http.MethodGet, tasks+"/"+first.Id, nil, &detail)
	var matching int
	for _, e := range detail.Entries {
		if e.Content == "Just checking in" {
			t.Fatal("implicit chat copied to Task")
		}
		if e.Content == input["text"] {
			matching++
		}
	}
	if matching != 1 {
		t.Fatalf("unexpected Task entries: %+v", detail.Entries)
	}
	d.must(t, http.MethodGet, tasks+"/"+second.Id, nil, &detail)
	if slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "Check the sign-in flow" }) {
		t.Fatalf("the other Task got entries: %+v", detail.Entries)
	}
}
