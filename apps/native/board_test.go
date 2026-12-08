package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
)

func submitNativeReview(ctx context.Context, client *workspaceClient, task api.TaskSummary) error {
	req, err := client.request(ctx, http.MethodPatch, "/api/tasks/"+task.Key, strings.NewReader(`{"status":"in_review"}`))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", strconv.FormatInt(task.Revision, 10))
	resp, err := client.send(req, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return workspaceStatusError(resp)
}

func TestUserQuickAddsATaskToTheBoard(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	app := desktopTestWorkspace(t, client)
	app.ChooseMenu("File", "Open Board")
	app.WaitFor("id:task-title", 15*time.Second)
	app.WaitFor("id:board-view >> text:No items to show.", 15*time.Second)
	if app.Exists("id:board-needs-you") || app.Exists("text:Blocked  0") || app.Exists("text:Completed  0") {
		t.Fatal("the empty Board shows a lane")
	}
	app.Type("id:task-title", "Ship a native task")
	app.WaitUntil(15*time.Second, func() bool { return !app.Find("role:button Add task").Props.Disabled })
	app.Press("role:button Add task")
	app.WaitFor("role:button T-1 · Ship a native task", 15*time.Second)
	list, err := loadJSON[api.TaskList](t.Context(), client, "/api/tasks?includeClosed=true")
	if err != nil || len(list.Tasks) != 1 || list.Tasks[0].Title != "Ship a native task" || list.Tasks[0].AssigneeBotId != "default" {
		t.Fatalf("native task list = %+v, %v", list, err)
	}
}

func TestUserSeesTheTaskAndAvatarInANarrowBoardPane(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	var task api.TaskSummary
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/tasks", api.TaskCreate{Title: "Workshop notes", AssigneeBotId: "default"}, &task); err != nil {
		t.Fatal(err)
	}
	app := desktopTestWorkspace(t, client)
	app.ChooseMenu("File", "Open Board")
	row := "id:board-view >> role:button " + task.Key + " · " + task.Title
	app.WaitFor(row+" >> text:Dex", 15*time.Second)
	app.Resize(640, 760) // The 240 pt sidebar leaves a 400 pt Board pane.
	app.WaitForGone(row+" >> text:Dex", 10*time.Second)
	if width := app.Find("id:board-view").Bounds().Size.Width; width != 400 {
		t.Fatalf("Board width = %v pt, want 400 pt", width)
	}
	app.Find(row + " >> text:" + task.Title)
	app.Find(row + " >> role:image")
	app.Resize(1120, 760)
	app.WaitFor(row+" >> text:Dex", 10*time.Second)
}

func TestUserReviewsTheLatestTaskAfterAConflict(t *testing.T) {
	t.Parallel()
	dex := startNativeDex(t, "")
	var changed atomic.Bool
	var fail atomic.Pointer[error]
	var client *workspaceClient
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/review") && changed.CompareAndSwap(false, true) {
			var task api.TaskSummary
			err := client.doJSON(r.Context(), http.MethodPost, r.URL.Path, api.TaskReview{Decision: api.TaskReviewDecisionRequestChanges, Note: new("Revised in another window")}, &task)
			if err == nil {
				err = submitNativeReview(r.Context(), client, task)
			}
			if err != nil {
				fail.Store(&err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	client = &workspaceClient{origin: server.URL}
	var task api.TaskSummary
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/tasks", api.TaskCreate{Title: "Review native work", AssigneeBotId: "default", Status: new(api.TaskCreateStatus("in_progress")), ReviewerKind: new(api.TaskReviewerKindOwner), Note: new("Check the **notes**.")}, &task); err != nil {
		t.Fatal(err)
	}
	if err := submitNativeReview(t.Context(), client, task); err != nil {
		t.Fatal(err)
	}
	app := desktopTestWorkspace(t, client)
	app.ChooseMenu("File", "Open Board")
	app.WaitFor("id:board-needs-you", 15*time.Second)
	app.WaitFor("id:board-needs-you >> text:"+task.Key+" · "+task.Title, 15*time.Second)
	if app.Exists("text:Active  1") {
		t.Fatal("the Owner review also appears in Active")
	}
	app.Press("id:board-needs-you >> text:" + task.Key + " · " + task.Title)
	app.WaitFor("id:task-review", 15*time.Second)
	app.Press("role:button Approve")
	app.WaitFor("id:review-conflict", 15*time.Second)
	if err := fail.Load(); err != nil {
		t.Fatal(*err)
	}
	current := func() api.TaskDetail {
		t.Helper()
		detail, err := loadJSON[api.TaskDetail](t.Context(), client, "/api/tasks/"+task.Key)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	detail := current()
	if detail.Task.Status != api.TaskStatusInReview {
		t.Fatalf("the second submission was auto-approved: %s", detail.Task.Status)
	}
	app.WaitUntil(15*time.Second, func() bool {
		buttons := app.Query("role:button Approve")
		return len(buttons) == 1 && !buttons[0].Props.Disabled
	})
	if !app.Find("role:button Request changes").Props.Disabled {
		t.Fatal("the change request did not require a note")
	}
	app.Type("id:review-note", "Check the retry path")
	app.WaitUntil(15*time.Second, func() bool { return !app.Find("role:button Request changes").Props.Disabled })
	app.Press("role:button Request changes")
	app.WaitForGone("id:task-review", 15*time.Second)
	detail = current()
	if detail.Task.Status != api.TaskStatusInProgress || detail.Entries[len(detail.Entries)-1].Content != "Check the retry path" {
		t.Fatalf("request changes did not save the note: %+v", detail)
	}
	if err := submitNativeReview(t.Context(), client, detail.Task); err != nil {
		t.Fatal(err)
	}
	app.WaitFor("id:task-review", 15*time.Second)
	app.Press("role:button Approve")
	app.WaitForGone("id:task-review", 15*time.Second)
	if got := current().Task.Status; got != api.TaskStatusDone {
		t.Fatalf("review status = %s", got)
	}
}
