package app_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func seedHistoricalHold(t *testing.T, conn *sql.DB, id, eventType, objectType, objectKey, content string) {
	t.Helper()
	ctx := t.Context()
	at := int64(1)
	if _, err := conn.ExecContext(ctx, `INSERT INTO events
		(id, namespace, event_type, objects, revision, content, source_url, occurred_at, received_at, disposition)
		VALUES (?, 'legacy/account', ?, json_array(json_object('type', ?, 'key', ?)), '', ?, '', ?, ?, 'unmatched')`,
		id, eventType, objectType, objectKey, content, at, at); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO event_holds (event_id, held_at) VALUES (?, ?)`, id, at); err != nil {
		t.Fatal(err)
	}
}

func TestUserAttachesAndDismissesHeldEvents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := controlWriteDB(t, dir)
	seedHistoricalHold(t, conn, "review-1", "review.submitted", "pull_request", "7", "Review 1")
	seedHistoricalHold(t, conn, "issue-1", "issue.opened", "issue", "1", "Fix login")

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

	// Then no holds remain and the Task shows the review and the object link.
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 0 || held.Total != 0 {
		t.Fatalf("decided events stay on Board: %+v", held)
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Id, nil, &detail)
	t.Logf("artifact: task entries=%+v links=%+v", detail.Entries, detail.Links)
	if len(detail.Entries) != 2 || !strings.Contains(detail.Entries[1].Content, "Review 1") {
		t.Fatalf("the Task must show the attached review: %+v", detail.Entries)
	}
	if len(detail.Links) != 1 || detail.Links[0].Type != "pull_request" || detail.Links[0].Key != "7" {
		t.Fatalf("the attach must link the PR: %+v", detail.Links)
	}
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 0 {
		t.Fatalf("a decided review must not be held: %+v", held.Events)
	}
	// An Owner decision is not an alert rule.
	if got := pendingTaskWakes(t, d.dataDir(t)); len(got) != 0 {
		t.Fatalf("a held event woke a Session: %q", got)
	}

	// The badge can count all open holds even when Board shows only the newest page.
	for id := 10; id < 111; id++ {
		seedHistoricalHold(t, conn, fmt.Sprintf("review-%d", id), "review.submitted", "pull_request", fmt.Sprint(id), "Review")
	}
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 100 || held.Total != 101 {
		t.Fatalf("held event page: got %d rows of %d, want 100 rows of 101", len(held.Events), held.Total)
	}
}
