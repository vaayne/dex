package app_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func TestUserUpdatesTaskByKeyAndUUID(t *testing.T) {
	t.Parallel()
	// Given an Owner Task that requires review.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	var task api.TaskSummary
	const tasks = "/api/tasks"
	d.must(t, http.MethodPost, tasks, map[string]string{
		"title": "Ship the Board", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	keyPath, uuidPath := tasks+"/"+task.Key, tasks+"/"+task.Id
	for _, path := range []string{keyPath, uuidPath} {
		var detail api.TaskDetail
		d.must(t, http.MethodGet, path, nil, &detail)
		if task.Key != fmt.Sprintf("T-%d", task.Number) || task.Number < 1 || detail.Task.Id != task.Id {
			t.Fatalf("unexpected Task identity: %+v, detail %+v", task, detail)
		}
	}

	// When the delivery submits the Task and the Owner's other tab still has the old revision.
	old := task.Revision
	withRevision := func(method, path string, revision int64, want int, body string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, d.srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", strconv.FormatInt(revision, 10))
		res, err := d.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: %d %s (%v)", method, path, res.StatusCode, raw, err)
		}
	}
	withRevision(http.MethodPatch, keyPath, old, http.StatusForbidden, `{"status":"in_review"}`)
	waitQuiet(t, conn)
	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, *task.ResponsibleSessionId, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "Board checks passed",
	}, &submitted)
	withRevision(http.MethodPatch, keyPath, old, http.StatusPreconditionFailed, `{"title":"Stale title"}`)
	withRevision(http.MethodPost, uuidPath+"/entries", old, http.StatusPreconditionFailed, `{"content":"Stale note"}`)
	d.must(t, http.MethodPost, uuidPath+"/entries", map[string]string{"kind": "assign", "content": "Forged entry"}, nil, http.StatusBadRequest)
	var revised api.TaskDetail
	d.must(t, http.MethodGet, keyPath, nil, &revised)
	if revised.Task.Title != task.Title || revised.Task.Status != "in_review" {
		t.Fatalf("unexpected review: %+v", revised)
	}

	// Removed /review endpoint returns 404.
	d.must(t, http.MethodPost, uuidPath+"/review", map[string]string{"decision": "approve"}, nil, http.StatusNotFound)

	// Then posting a Timeline entry sends in_review back to in_progress on the same Session,
	// and closing with a stale If-Match revision fails with 412.
	d.must(t, http.MethodPost, uuidPath+"/entries", map[string]string{"content": "Add tests"}, nil, http.StatusCreated)
	d.must(t, http.MethodGet, keyPath, nil, &revised)
	task = revised.Task
	if task.Status != "in_progress" {
		t.Fatalf("status = %s after Owner feedback entry", task.Status)
	}
	waitQuiet(t, conn)
	taskToolJSON(t, d, *task.ResponsibleSessionId, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "Board checks and tests passed",
	}, &submitted)
	withRevision(http.MethodPatch, keyPath, task.Revision, http.StatusPreconditionFailed, `{"status":"done"}`)
	d.must(t, http.MethodGet, keyPath, nil, &revised)
	withRevision(http.MethodPatch, keyPath, revised.Task.Revision, http.StatusOK, `{"status":"done"}`)
	d.must(t, http.MethodGet, keyPath, nil, &revised)
	task = revised.Task
	if task.Status != "done" {
		t.Fatalf("status = %s, want done", task.Status)
	}
	var list api.TaskList
	d.must(t, http.MethodGet, tasks, nil, &list)
	if len(list.Tasks) != 0 {
		t.Fatalf("default Board shows closed Tasks: %+v", list)
	}
	d.must(t, http.MethodGet, tasks+"?includeClosed=true&status=done&botId=default", nil, &list)
	if len(list.Tasks) != 1 || list.Tasks[0].Id != task.Id {
		t.Fatalf("filtered Board: %+v", list)
	}
}

func TestUserReassignmentDoesNotTransferAQuestionOrOldSession(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	coder := d.createCoder(t)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Choose a fix", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	old := *task.ResponsibleSessionId
	d.send(t, old, askJSON)
	question := d.awaitQuestion(t, old, "open")
	d.awaitIdle(t, old)

	path := "/api/tasks/" + task.Key
	d.must(t, http.MethodPatch, path, map[string]string{"assigneeBotId": coder.ID}, &task)
	if task.ResponsibleSessionId == nil || *task.ResponsibleSessionId == old {
		t.Fatalf("reassignment reused delivery: %+v", task)
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Questions) != 0 || !slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Kind == "assign" }) {
		t.Fatalf("old question transferred or assignment was not recorded: %+v", detail)
	}
	resp := d.request(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", old), taskJSON(t, map[string]string{
		"id": uuid.NewV7().String(), "text": "Yes", "answersQuestionId": question.ID,
	}), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode == http.StatusAccepted {
		t.Fatal("the retired Session admitted an answer as new work")
	}
}

func TestUserChangeEventsRequireTheAccessToken(t *testing.T) {
	t.Parallel()
	// Given a server with an access token.
	const token = "board-test-token"
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), Token: token})
	const path = "/api/events/stream"

	// An unsigned request cannot open the stream.
	d.must(t, http.MethodGet, path, nil, nil, http.StatusUnauthorized)

	// The authorized client can open the stream.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("authorized stream: %d %v", res.StatusCode, res.Header)
	}
}

func TestUserWaitsForExternalReview(t *testing.T) {
	t.Parallel()
	// Given an active delivery.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Review", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	path := "/api/tasks/" + task.Key
	// When the current delivery registers a wait, settlement does not arm a liveness check.
	var info tasktools.TaskInfo
	taskToolJSON(t, d, *task.ResponsibleSessionId, "task_update", map[string]any{"id": task.Key, "externalWait": map[string]string{"target": "Maintainer", "reason": "Approval"}}, &info)
	waitQuiet(t, conn)
	var current api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &current)
	if !info.Blocked || current.Task.NextCheckAt != nil || len(current.Blockers) != 1 || current.Blockers[0].ExternalWait.Reason != "Approval" {
		t.Fatalf("delivery wait: %+v", current)
	}
	// When the Owner updates the wait.
	d.must(t, http.MethodPatch, path, map[string]any{"externalWait": map[string]string{"target": "Maintainer", "reason": "Review"}}, &task)
	// Then the same delivery can resume from a Timeline post.
	if !task.Blocked {
		t.Fatal("external wait missing")
	}
	id := *task.ResponsibleSessionId
	d.must(t, http.MethodPost, path+"/entries", map[string]string{"content": "Approved"}, nil, http.StatusCreated)
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Blocked || *detail.Task.ResponsibleSessionId != id || detail.Task.Status != "in_progress" {
		t.Fatalf("%+v", detail.Task)
	}
}
