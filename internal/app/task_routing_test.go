package app_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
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

	// When the owner posts a Timeline note on the first Task, delivery receives it with Task context.
	const noteText = "Check the sign-in flow"
	d.must(t, http.MethodPost, tasks+"/"+first.Key+"/entries", map[string]string{"content": noteText}, nil, http.StatusCreated)
	d.watch(t, *first.ResponsibleSessionId).until(t, "delivery gets Task context and owner note", func(tr *transcript) bool {
		return answeredWith(`"Title":"Login"`)(tr) && answeredWith(noteText)(tr)
	})

	// Ordinary follow-ups sent directly to the delivery Session stay in its transcript without copying to the Timeline.
	path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", *first.ResponsibleSessionId)
	d.must(t, http.MethodPost, path, map[string]string{"id": uuid.NewV7().String(), "text": "Just checking in"}, nil, http.StatusAccepted)
	d.watch(t, *first.ResponsibleSessionId).until(t, "follow-up in Session", func(tr *transcript) bool {
		if answeredWith("cannot set status to done or ready")(tr) {
			t.Fatal("delivery prompt still forbids ready")
		}
		return answeredWith("in_review")(tr) && answeredWith("result")(tr) &&
			slices.ContainsFunc(tr.items, func(i item) bool { return i.Kind == "user" && i.Text == "Just checking in" })
	})
	var detail api.TaskDetail
	d.must(t, http.MethodGet, tasks+"/"+first.Id, nil, &detail)
	var matching int
	for _, e := range detail.Entries {
		if e.Content == "Just checking in" {
			t.Fatal("implicit chat copied to Task")
		}
		if e.Content == noteText {
			matching++
		}
	}
	if matching != 1 {
		t.Fatalf("unexpected Task entries: %+v", detail.Entries)
	}
	d.must(t, http.MethodGet, tasks+"/"+second.Id, nil, &detail)
	if slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == noteText }) {
		t.Fatalf("the other Task got entries: %+v", detail.Entries)
	}
}
