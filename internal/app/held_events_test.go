package app_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

func TestUserAttachesAndDismissesHeldEvents(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	secret := strings.Repeat("h", 40)
	// Given a Source that holds unmatched events and creates no Task.
	source := webhookSource(t, d, api.PluginSourceSettings{Name: "Reviews", HoldUnmatched: true}, secret)
	review := func(id, pull int) webhookEvent {
		return webhookEvent{Type: "review.submitted", ChangeKey: fmt.Sprintf("review:%d", id), Objects: []webhookObject{{Type: "pull_request", Key: fmt.Sprint(pull)}},
			Content: fmt.Sprintf("Review %d", id), SourceURL: fmt.Sprintf("https://github.com/o/r/pull/%d", pull)}
	}

	// When a review of an unlinked PR and an Issue arrive, and the review arrives again.
	deliverWebhook(t, d, source, secret, "review-1", review(1, 7))
	deliverWebhook(t, d, source, secret, "issue-1", webhookEvent{Type: "issue.opened", ChangeKey: "issue:17", Objects: []webhookObject{{Type: "issue", Key: "1"}}, Title: "Fix login"})
	deliverWebhook(t, d, source, secret, "review-1-again", review(1, 7))

	// Then Board holds the two events once each, and no Task exists yet.
	var held api.ListHeldEvents200JSONResponse
	d.must(t, http.MethodGet, "/api/sources/held-events", nil, nil, http.StatusNotFound)
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	t.Logf("artifact: held=%+v", held.Events)
	types := map[string]api.HeldEvent{}
	for _, e := range held.Events {
		types[e.EventType] = e
	}
	pr, issue := types["review.submitted"], types["issue.opened"]
	if len(held.Events) != 2 || held.Total != 2 || pr.Reason != api.Unmatched || !strings.Contains(pr.Content, "Review 1") ||
		len(pr.Objects) != 1 || pr.Objects[0].Key != "7" || issue.Id == "" {
		t.Fatalf("Board must hold the review and the Issue: %+v", held)
	}
	var tasks api.TaskList
	d.must(t, http.MethodGet, "/api/tasks", nil, &tasks)
	if len(tasks.Tasks) != 0 {
		t.Fatalf("a held event must not create a Task: %+v", tasks.Tasks)
	}

	// When the owner attaches the review to a new Task and dismisses the Issue.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Ship PR 7"}, &task, http.StatusCreated)
	attach := map[string]string{"botId": "default", "taskId": task.Id}
	d.must(t, http.MethodPost, "/api/events/held/"+pr.Id+"/attach", attach, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, "/api/events/held/"+pr.Id+"/attach", attach, nil, http.StatusNotFound)
	d.must(t, http.MethodPost, "/api/events/held/"+issue.Id+"/dismiss", nil, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, "/api/events/held/"+issue.Id+"/dismiss", nil, nil, http.StatusNotFound)

	// Then no holds remain, the Task shows the review, and the PR now routes to the Task.
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 0 || held.Total != 0 {
		t.Fatalf("decided events stay on Board: %+v", held)
	}
	deliverWebhook(t, d, source, secret, "review-3", review(3, 7))
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Id, nil, &detail)
	t.Logf("artifact: task entries=%+v links=%+v", detail.Entries, detail.Links)
	if len(detail.Entries) != 3 || !strings.Contains(detail.Entries[2].Content, "Review 3") || !strings.Contains(detail.Entries[1].Content, "Review 1") {
		t.Fatalf("the Task must show the attached review and the next one: %+v", detail.Entries)
	}
	if len(detail.Links) != 1 || detail.Links[0].Type != "pull_request" || detail.Links[0].Key != "7" {
		t.Fatalf("the attach must link the PR: %+v", detail.Links)
	}
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 0 {
		t.Fatalf("a routed review must not be held: %+v", held.Events)
	}
	// An Owner decision is not an alert rule.
	if got := pendingTaskWakes(t, d.dataDir(t)); len(got) != 0 {
		t.Fatalf("a held event woke a Session: %q", got)
	}

	// The badge can count all open holds even when Board shows only the newest page.
	for id := 10; id < 111; id++ {
		deliverWebhook(t, d, source, secret, fmt.Sprintf("review-%d", id), review(id, id))
	}
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 100 || held.Total != 101 {
		t.Fatalf("held event page: got %d rows of %d, want 100 rows of 101", len(held.Events), held.Total)
	}
}
