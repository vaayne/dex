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

func TestUserReviewsDeliveryOnce(t *testing.T) {
	t.Parallel()
	// Given a delivery with a diagnostic result and a remaining gap.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	var row api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Build probe", "assigneeBotId": "default", "status": "in_progress"}, &row, http.StatusCreated)
	waitQuiet(t, conn)
	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, *row.ResponsibleSessionId, "task_update", map[string]any{
		"id": row.Key, "status": "in_review", "result": "Diagnosis complete",
		"review": map[string]any{"type": "diagnostic", "summary": "Diagnosis complete", "gap": "Migration pending", "next": "Keep Mac", "items": []map[string]any{{"number": 2, "change": "Missing SDK", "sample": "Linux", "after": "No output"}}},
	}, &submitted)
	path := "/api/tasks/" + row.Key
	var detail struct {
		Entries []struct {
			ID     int64 `json:"id"`
			Review *struct {
				Gap string `json:"gap"`
			} `json:"review"`
		} `json:"entries"`
	}
	d.must(t, http.MethodGet, path, nil, &detail)
	initial := make(map[int64]bool, len(detail.Entries))
	var id int64
	for _, e := range detail.Entries {
		initial[e.ID] = true
		if e.Review != nil && e.Review.Gap == "Migration pending" {
			id = e.ID
		}
	}
	if id == 0 {
		t.Fatal("missing diagnostic gap on review entry")
	}
	// When two tabs submit the same feedback.
	statuses := make(chan int, 2)
	submit := func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+path+"/entries", strings.NewReader(fmt.Sprintf(`{"reviewEntryId":%d,"items":[{"number":2,"action":"comment","text":"Show logs"}]}`, id)))
		if err != nil {
			t.Error(err)
			statuses <- 0
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", strconv.FormatInt(submitted.Revision, 10))
		res, err := d.srv.Client().Do(req)
		if err != nil {
			t.Error(err)
			statuses <- 0
			return
		}
		res.Body.Close()
		statuses <- res.StatusCode
	}
	go submit()
	submit()
	got := []int{<-statuses, <-statuses}
	slices.Sort(got)
	if !slices.Equal(got, []int{http.StatusCreated, http.StatusPreconditionFailed}) {
		t.Fatalf("feedback statuses %v", got)
	}
	submit()
	if status := <-statuses; status != http.StatusPreconditionFailed {
		t.Fatalf("retry status %d", status)
	}
	// Then one entry returns the delivery to work.
	var after api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &after)
	var prior, notes, progress, reconciled int
	var unexpected []api.TaskEntry
	for _, entry := range after.Entries {
		if initial[entry.Id] {
			prior++
			continue
		}
		switch {
		case entry.ActorKind == "owner" && entry.Kind == api.TaskEntryKindNote && entry.ReviewEntryId != nil && *entry.ReviewEntryId == id:
			notes++
		case entry.Kind == api.TaskEntryKindStatus && entry.Status != nil && *entry.Status == api.TaskStatusInProgress:
			progress++
		case entry.Kind == api.TaskEntryKindUpdate && entry.ActorKind == "system":
			reconciled++
		default:
			unexpected = append(unexpected, entry)
		}
	}
	if after.Task.Status != api.TaskStatusInProgress || prior != len(initial) || notes != 1 || progress != 1 || len(unexpected) != 0 {
		t.Fatalf("unexpected feedback: status=%q prior=%d/%d notes=%d progress=%d reconciled=%d unexpected=%+v", after.Task.Status, prior, len(initial), notes, progress, reconciled, unexpected)
	}
}

func TestUserCannotSendAnOldPlanDraft(t *testing.T) {
	t.Parallel()
	// Given a plan from the current delivery.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	var row api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Choose a design", "assigneeBotId": "default", "status": "in_progress"}, &row, http.StatusCreated)
	waitQuiet(t, conn)
	path := "/api/tasks/" + row.Key
	plan := map[string]any{"id": row.Key, "content": "Plan", "review": map[string]any{
		"type": "plan", "summary": "Share a Bot", "gap": "No implementation", "next": "Choose scope",
		"items": []map[string]any{{"number": 1, "change": "Require consent", "sample": "Design", "after": "Owner chooses"}}}}
	var first, second tasktools.TaskEntryInfo
	taskToolJSON(t, d, *row.ResponsibleSessionId, "task_post", plan, &first)
	var detail api.TaskDetail
	check := func(id int64, want int) {
		t.Helper()
		detail = api.TaskDetail{}
		d.must(t, http.MethodGet, path, nil, &detail)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+path+"/entries", strings.NewReader(fmt.Sprintf(`{"reviewEntryId":%d,"items":[{"number":1,"action":"defer","text":"Needs scope","owner":"Design","resume":"After decision"}]}`, id)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", strconv.FormatInt(detail.Task.Revision, 10))
		res, err := d.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("feedback status %d, want %d", res.StatusCode, want)
		}
	}
	// When another revision replaces the plan, even a fresh Task revision cannot retarget old feedback.
	taskToolJSON(t, d, *row.ResponsibleSessionId, "task_post", plan, &second)
	check(first.ID, http.StatusPreconditionFailed)
	d.send(t, *row.ResponsibleSessionId, "ask_user "+taskJSON(t, map[string]any{"planEntryId": second.ID, "question": "Use this scope?", "options": []string{"Yes", "No"}}))
	eventually(t, "plan question", func() (bool, any) {
		var current api.TaskDetail
		d.must(t, http.MethodGet, path, nil, &current)
		return len(current.Questions) == 1, current.Questions
	})
	check(second.ID, http.StatusCreated)
	// Then feedback leaves the plan open. Stop fences the second draft too.
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Status != "in_progress" || len(detail.Questions) != 1 {
		t.Fatal(detail.Task.Status)
	}
	d.must(t, http.MethodPatch, path, map[string]string{"deliveryAction": "stop"}, nil)
	check(second.ID, http.StatusPreconditionFailed)
	if detail.Task.Status != "ready" || detail.Task.Review != nil {
		t.Fatal("stop left an active plan")
	}
}

func TestUserReviewsResultsWithoutReusingPlanEvidence(t *testing.T) {
	t.Parallel()
	// Given a plan with one proposed outcome and a bound question.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := sessionDB(t, d)
	var row api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Build", "assigneeBotId": "default", "status": "in_progress"}, &row, http.StatusCreated)
	waitQuiet(t, conn)
	path := "/api/tasks/" + row.Key
	sid := *row.ResponsibleSessionId
	review := map[string]any{"type": "plan", "summary": "Plan", "gap": "Unverified", "next": "Review", "items": []map[string]any{{"number": 1, "change": "Save", "sample": "Design", "after": "Expected"}}}
	var plan tasktools.TaskEntryInfo
	taskToolJSON(t, d, sid, "task_post", map[string]any{"id": row.Key, "content": "Plan", "review": review}, &plan)
	d.send(t, sid, "ask_user "+taskJSON(t, map[string]any{"planEntryId": plan.ID, "question": "Proceed?", "options": []string{"Yes", "No"}}))
	var question string
	eventually(t, "plan question", func() (bool, any) {
		var current api.TaskDetail
		d.must(t, http.MethodGet, path, nil, &current)
		if len(current.Questions) == 1 {
			question = current.Questions[0].Id
		}
		return question != "", current.Questions
	})
	// When the Owner answers, a fresh revision cannot reopen the plan.
	d.setModel(t, "echo")
	d.must(t, http.MethodPost, path+"/entries", map[string]string{"answersQuestionId": question, "content": "Yes"}, nil, http.StatusCreated)
	waitQuiet(t, conn)
	var current api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &current)
	if current.Task.Review != nil || current.Task.Status != "in_progress" {
		t.Error("answered plan still active")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+path+"/entries", strings.NewReader(fmt.Sprintf(`{"reviewEntryId":%d,"items":[{"number":1,"action":"comment","text":"old draft"}]}`, plan.ID)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", strconv.FormatInt(current.Task.Revision, 10))
	res, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("answered plan feedback status %d", res.StatusCode)
	}
	waitQuiet(t, conn)
	// Then item 1 refers to the plan without treating the design as an earlier result.
	review["type"] = "delivery"
	review["items"] = []map[string]any{{"number": 1, "change": "Save", "sample": "Browser", "after": "Saved"}}
	taskToolJSON(t, d, sid, "task_update", map[string]any{"id": row.Key, "result": "Saved", "status": "in_review", "review": review}, new(tasktools.TaskInfo))
	var result api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &result)
	if r := result.Task.Review; r == nil || r.PlanEntryID != plan.ID || r.PreviousEntryID != 0 {
		t.Fatalf("incorrect result references: %+v", r)
	}
}
