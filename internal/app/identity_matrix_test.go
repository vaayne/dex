package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	tasksvc "github.com/vaayne/dex/internal/task"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func matrixBot(t *testing.T, d *dex, name string) apiBot {
	t.Helper()
	var b apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": name, "provider": "faux", "modelId": "echo", "thinkingLevel": "off",
	}, &b, http.StatusCreated)
	return b
}

func matrixMain(t *testing.T, d *dex, botID string) int64 {
	t.Helper()
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/"+botID+"/sessions/main", nil, &main)
	return main.ID
}

func matrixProject(t *testing.T, d *dex, name, instructions, workdir string) bot.Project {
	t.Helper()
	var p bot.Project
	body := map[string]any{"name": name, "instructions": instructions}
	if workdir != "" {
		body["workdir"] = map[string]string{"runnerId": "local", "path": workdir}
	}
	d.must(t, http.MethodPost, "/api/projects", body, &p, http.StatusCreated)
	return p
}

func matrixTool(t *testing.T, d *dex, botID string, sessionID int64, name string, args any) string {
	t.Helper()
	setBotSessionModel(t, d, botID, sessionID, "tool")
	out := taskTurnForBot(t, d, botID, sessionID, name+" "+taskJSON(t, args))
	setBotSessionModel(t, d, botID, sessionID, "echo")
	return out
}

func matrixToolJSON(t *testing.T, out string, dst any) {
	t.Helper()
	body, ok := strings.CutPrefix(out, "tool: ")
	if !ok {
		t.Fatalf("tool failed: %s", out)
	}
	if err := json.Unmarshal([]byte(body), dst); err != nil {
		t.Fatalf("tool result %q: %v", body, err)
	}
}

func matrixExpectDenied(t *testing.T, out string) {
	t.Helper()
	const marker = "task action not allowed"
	if strings.HasPrefix(out, "tool: ") || !strings.Contains(out, marker) {
		t.Fatalf("expected rejected tool call containing %q, got %q", marker, out)
	}
}

func matrixTask(t *testing.T, d *dex, key string) api.TaskDetail {
	t.Helper()
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+key, nil, &detail)
	return detail
}

func matrixSession(t *testing.T, d *dex, botID string, sessionID int64) api.Session {
	t.Helper()
	var session api.Session
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/%s/sessions/%d", botID, sessionID), nil, &session)
	return session
}

func matrixSessions(t *testing.T, d *dex, botID string) []api.Session {
	t.Helper()
	var list api.SessionList
	d.must(t, http.MethodGet, "/api/bots/"+botID+"/sessions", nil, &list)
	return list.Sessions
}

func matrixFindSession(t *testing.T, sessions []api.Session, id int64) api.Session {
	t.Helper()
	for _, s := range sessions {
		if s.Id == id {
			return s
		}
	}
	t.Fatalf("session %d not in list %+v", id, sessions)
	return api.Session{}
}

func matrixTaskSession(detail api.TaskDetail, title string) api.TaskSession {
	for _, s := range detail.Sessions {
		if s.Title == title {
			return s
		}
	}
	return api.TaskSession{}
}

func matrixGeneration(t *testing.T, conn *sql.DB, taskID string) int64 {
	t.Helper()
	var gen int64
	if err := conn.QueryRowContext(t.Context(), `SELECT generation FROM tasks WHERE id = ?`, taskID).Scan(&gen); err != nil {
		t.Fatal(err)
	}
	return gen
}

func matrixReviewWakeCount(t *testing.T, conn *sql.DB, taskID string, gen, sessionID int64) int {
	t.Helper()
	prefix := tasksvc.AttentionWakePrefix(taskID, gen) + "review:"
	return count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`, sessionID, prefix+"%")
}

func matrixAssertLocalWorkdir(t *testing.T, got *api.Workdir, path string) {
	t.Helper()
	if got == nil || got.RunnerID != "local" || got.Path != path {
		t.Fatalf("workdir = %+v, want local:%s", got, path)
	}
}

func matrixPtrString(v *string, want string) bool {
	return v != nil && *v == want
}

func matrixProjectRef(v *string, want string) bool {
	if want == "" {
		return v == nil || *v == ""
	}
	return v != nil && *v == want
}

func matrixPtrInt64(v *int64, want int64) bool {
	return v != nil && *v == want
}

func matrixSpawnChild(t *testing.T, d *dex, botID string, sessionID int64, args map[string]any) childRef {
	t.Helper()
	setBotSessionModel(t, d, botID, sessionID, "spawn")
	out := taskTurnForBot(t, d, botID, sessionID, taskJSON(t, args))
	body, ok := strings.CutPrefix(html.UnescapeString(out), "spawn: ")
	if !ok {
		t.Fatalf("spawn %v failed: %s", args["title"], out)
	}
	var ref childRef
	if err := json.Unmarshal([]byte(body), &ref); err != nil {
		t.Fatalf("spawn result %q: %v", body, err)
	}
	if ref.ID == "" || ref.Title == "" {
		t.Fatalf("spawn returned %+v", ref)
	}
	return ref
}

func matrixChildID(t *testing.T, ref childRef) int64 {
	t.Helper()
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil {
		t.Fatalf("child ID %q: %v", ref.ID, err)
	}
	return id
}

func matrixFindWorkBranch(t *testing.T, d *dex, query, rootKey string) api.WorkBranch {
	t.Helper()
	var page api.WorkPage
	d.must(t, http.MethodGet, "/api/work/sessions"+query, nil, &page)
	for _, group := range [][]api.WorkBranch{page.Needs, page.Pinned, page.Active, page.Recent} {
		for _, branch := range group {
			if branch.Root.Key == rootKey {
				return branch
			}
		}
	}
	t.Fatalf("work branch %s not found in %+v", rootKey, page)
	return api.WorkBranch{}
}

func matrixWorkChild(branch api.WorkBranch, sessionID int64) api.WorkItem {
	for _, child := range branch.Children {
		if child.Session != nil && child.Session.Id == sessionID {
			return child
		}
	}
	return api.WorkItem{}
}

func matrixConvertSource(t *testing.T, d *dex, source string) bot.Project {
	t.Helper()
	preview := convertSource(t, d, source)
	var list struct {
		Projects []bot.Project `json:"projects"`
	}
	d.must(t, http.MethodGet, "/api/projects", nil, &list)
	for _, p := range list.Projects {
		if p.Name == preview.ProjectName {
			return p
		}
	}
	t.Fatalf("converted project %q not found in %+v", preview.ProjectName, list.Projects)
	return bot.Project{}
}

func TestIdentityMatrixProjectsTasksIsolation(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDex(t, dataDir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dataDir)

	coder := matrixBot(t, d, "Matrix Coder")
	helper := matrixBot(t, d, "Matrix Helper")
	reviewer := matrixBot(t, d, "Matrix Reviewer")
	coderMain := matrixMain(t, d, coder.ID)
	helperMain := matrixMain(t, d, helper.ID)
	reviewerMain := matrixMain(t, d, reviewer.ID)
	// Bot Main sessions process isolated wakes in echo mode.
	dexProj := matrixProject(t, d, "Matrix Dex", "dex project instructions", t.TempDir())
	recProj := matrixProject(t, d, "Matrix Recally", "recally project instructions", t.TempDir())
	for _, id := range []int64{dexProj.MainSessionID, recProj.MainSessionID} {
		setBotSessionModel(t, d, "coordinator", id, "echo")
	}
	setBotSessionModel(t, d, coder.ID, coderMain, "echo")
	setBotSessionModel(t, d, helper.ID, helperMain, "echo")
	setBotSessionModel(t, d, reviewer.ID, reviewerMain, "echo")

	var helperProj api.Session
	d.must(t, http.MethodPost, "/api/bots/"+helper.ID+"/sessions", map[string]any{"projectId": dexProj.ID}, &helperProj, http.StatusCreated)

	d1Dir, d2Dir, recDir := t.TempDir(), t.TempDir(), t.TempDir()
	var d1 api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"projectId": dexProj.ID, "assigneeBotId": coder.ID, "title": "Matrix Dex Task A",
		"status": "in_progress", "workdir": api.Workdir{RunnerID: "local", Path: d1Dir},
	}, &d1, http.StatusCreated)

	var d2Info tasktools.TaskInfo
	matrixToolJSON(t, matrixTool(t, d, helper.ID, helperProj.Id, "task_new", map[string]any{
		"assigneeBotId": coder.ID, "title": "Matrix Dex Task B", "status": "in_progress",
		"workdir": api.Workdir{RunnerID: "local", Path: d2Dir},
	}), &d2Info)
	d2 := matrixTask(t, d, d2Info.Key).Task

	var recTask api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"projectId": recProj.ID, "assigneeBotId": coder.ID, "title": "Matrix Recally Task",
		"status": "in_progress", "workdir": api.Workdir{RunnerID: "local", Path: recDir},
	}, &recTask, http.StatusCreated)

	var noProject api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"assigneeBotId": coder.ID, "title": "Matrix Standalone Task", "status": "in_progress",
	}, &noProject, http.StatusCreated)
	waitQuiet(t, conn)

	// Project lists, task owners, assignees, and pinned workdirs.
	var dexList, recList, noneList api.TaskList
	d.must(t, http.MethodGet, "/api/tasks?projectId="+dexProj.ID, nil, &dexList)
	d.must(t, http.MethodGet, "/api/tasks?projectId="+recProj.ID, nil, &recList)
	d.must(t, http.MethodGet, "/api/tasks?projectId=none&includeClosed=true", nil, &noneList)
	keys := func(list api.TaskList) []string {
		out := make([]string, len(list.Tasks))
		for i, task := range list.Tasks {
			out[i] = task.Key
		}
		return out
	}
	if !slices.Contains(keys(dexList), d1.Key) || !slices.Contains(keys(dexList), d2.Key) || slices.Contains(keys(dexList), recTask.Key) || slices.Contains(keys(dexList), noProject.Key) {
		t.Fatalf("Dex task list = %+v", dexList.Tasks)
	}
	if !slices.Contains(keys(recList), recTask.Key) || slices.Contains(keys(recList), d1.Key) {
		t.Fatalf("Recally task list = %+v", recList.Tasks)
	}
	if !slices.Contains(keys(noneList), noProject.Key) || slices.Contains(keys(noneList), d1.Key) {
		t.Fatalf("standalone task list = %+v", noneList.Tasks)
	}
	for _, tc := range []struct {
		task       api.TaskSummary
		projectID  string
		ownerBotID string
		assignee   string
		workdir    string
	}{
		{d1, dexProj.ID, "coordinator", coder.ID, d1Dir},
		{d2, dexProj.ID, "coordinator", coder.ID, d2Dir},
		{recTask, recProj.ID, "coordinator", coder.ID, recDir},
		{noProject, "", coder.ID, coder.ID, ""},
	} {
		detail := matrixTask(t, d, tc.task.Key)
		if detail.Task.OwnerBotId != tc.ownerBotID || detail.Task.AssigneeBotId != tc.assignee || !matrixProjectRef(detail.Task.ProjectId, tc.projectID) {
			t.Fatalf("task %s identity = %+v", tc.task.Key, detail.Task)
		}
		if tc.workdir != "" {
			matrixAssertLocalWorkdir(t, detail.Task.Workdir, tc.workdir)
		}
		if detail.Task.ResponsibleSessionId == nil || *detail.Task.ResponsibleSessionId == 0 {
			t.Fatalf("task %s has no delivery session", tc.task.Key)
		}
	}
	d1Delivery := *matrixTask(t, d, d1.Key).Task.ResponsibleSessionId
	if _, ok := map[int64]bool{d1Delivery: true}[*d2.ResponsibleSessionId]; ok || d1Delivery == *d2.ResponsibleSessionId || d1Delivery == *recTask.ResponsibleSessionId {
		t.Fatal("parallel Tasks reused a delivery session")
	}

	// Cross-Bot two-level children: Coder delivery -> Helper child -> Reviewer grandchild.
	reviewerArgs := map[string]any{
		"bot": reviewer.ID, "title": "Matrix Reviewer", "message": "reviewer hello",
		"provider": "faux", "modelId": "echo",
	}
	helperArgs := map[string]any{
		"bot": helper.ID, "title": "Matrix Helper", "message": taskJSON(t, reviewerArgs),
		"provider": "faux", "modelId": "spawn",
	}
	helperRef := matrixSpawnChild(t, d, coder.ID, d1Delivery, helperArgs)
	helperChildID := matrixChildID(t, helperRef)
	var d1Detail api.TaskDetail
	eventually(t, "D1 linked descendant tree", func() (bool, any) {
		d1Detail = matrixTask(t, d, d1.Key)
		return len(d1Detail.Sessions) == 3, d1Detail.Sessions
	})
	waitQuiet(t, conn)
	helperDetail := matrixTaskSession(d1Detail, "Matrix Helper")
	reviewerDetail := matrixTaskSession(d1Detail, "Matrix Reviewer")
	if helperDetail.SessionId != helperChildID || reviewerDetail.SessionId == 0 {
		t.Fatalf("linked sessions = %+v", d1Detail.Sessions)
	}
	reviewerChildID := reviewerDetail.SessionId
	for _, tc := range []struct {
		name     string
		botID    string
		session  int64
		wantBot  string
		wantText string
	}{
		{"delivery", coder.ID, d1Delivery, coder.ID, ""},
		{"helper", helper.ID, helperChildID, helper.ID, ""},
		{"reviewer", reviewer.ID, reviewerChildID, reviewer.ID, ""},
	} {
		var botID string
		err := conn.QueryRowContext(t.Context(), `SELECT bot_id FROM sessions WHERE id = ?`, tc.session).Scan(&botID)
		if err != nil || botID != tc.wantBot {
			t.Fatalf("%s session %d bot = %q err=%v", tc.name, tc.session, botID, err)
		}
		if taskSess := func() api.TaskSession {
			for _, s := range d1Detail.Sessions {
				if s.SessionId == tc.session {
					return s
				}
			}
			return api.TaskSession{}
		}(); taskSess.BotId != tc.wantBot {
			t.Fatalf("%s Task detail bot = %+v", tc.name, taskSess)
		}
		_ = tc.wantText
	}
	deliverySession := matrixSession(t, d, coder.ID, d1Delivery)
	if !matrixPtrString(deliverySession.ProjectId, dexProj.ID) || !matrixPtrString(deliverySession.TaskKey, d1.Key) || deliverySession.ParentId != nil || deliverySession.Cwd != d1Dir {
		t.Fatalf("delivery session = %+v", deliverySession)
	}
	helperSession := matrixSession(t, d, helper.ID, helperChildID)
	if !matrixPtrString(helperSession.ProjectId, dexProj.ID) || !matrixPtrString(helperSession.TaskKey, d1.Key) ||
		!matrixPtrInt64(helperSession.ParentId, d1Delivery) || !matrixPtrString(helperSession.ParentBotId, coder.ID) || helperSession.Cwd != d1Dir {
		t.Fatalf("helper session = %+v", helperSession)
	}
	reviewerSession := matrixSession(t, d, reviewer.ID, reviewerChildID)
	if !matrixPtrString(reviewerSession.ProjectId, dexProj.ID) || !matrixPtrString(reviewerSession.TaskKey, d1.Key) ||
		!matrixPtrInt64(reviewerSession.ParentId, helperChildID) || !matrixPtrString(reviewerSession.ParentBotId, helper.ID) || reviewerSession.Cwd != d1Dir {
		t.Fatalf("reviewer session = %+v", reviewerSession)
	}
	if got := matrixFindSession(t, matrixSessions(t, d, helper.ID), helperChildID); !matrixPtrInt64(got.ParentId, d1Delivery) || !matrixPtrString(got.ParentBotId, coder.ID) || !matrixPtrString(got.TaskKey, d1.Key) {
		t.Fatalf("helper list row = %+v", got)
	}
	if got := matrixFindSession(t, matrixSessions(t, d, reviewer.ID), reviewerChildID); !matrixPtrInt64(got.ParentId, helperChildID) || !matrixPtrString(got.ParentBotId, helper.ID) || !matrixPtrString(got.TaskKey, d1.Key) {
		t.Fatalf("reviewer list row = %+v", got)
	}
	if got := matrixFindSession(t, matrixSessions(t, d, coder.ID), d1Delivery); !matrixPtrString(got.TaskKey, d1.Key) || !matrixPtrString(got.ProjectId, dexProj.ID) {
		t.Fatalf("delivery list row = %+v", got)
	}

	// Work groups the task and all descendants under the Task root with each executor Bot.
	branch := matrixFindWorkBranch(t, d, "?projectId="+dexProj.ID+"&limit=100", d1.Key)
	if branch.Root.Task == nil || !matrixPtrString(branch.Root.Task.ProjectId, dexProj.ID) ||
		!matrixPtrString(branch.Root.Task.OwnerBotId, "coordinator") || !matrixPtrString(branch.Root.Task.AssigneeBotId, coder.ID) {
		t.Fatalf("D1 work root = %+v", branch.Root)
	}
	for _, tc := range []struct {
		session int64
		botID   string
	}{
		{d1Delivery, coder.ID},
		{helperChildID, helper.ID},
		{reviewerChildID, reviewer.ID},
	} {
		child := matrixWorkChild(branch, tc.session)
		if child.Session == nil || child.BotId != tc.botID || !matrixPtrString(child.Session.BotId, tc.botID) {
			t.Fatalf("work child session %d = %+v", tc.session, child)
		}
	}
	d2Branch := matrixFindWorkBranch(t, d, "?projectId="+dexProj.ID+"&limit=100", d2.Key)
	if d2Branch.Root.Task == nil || !matrixPtrString(d2Branch.Root.Task.ProjectId, dexProj.ID) || !matrixPtrString(d2Branch.Root.Task.OwnerBotId, "coordinator") {
		t.Fatalf("D2 work root = %+v", d2Branch.Root)
	}

	// D1 review wakes only Dex Main.
	var submitted tasktools.TaskInfo
	matrixToolJSON(t, matrixTool(t, d, coder.ID, d1Delivery, "task_update", map[string]string{
		"id": d1.Key, "status": "in_review", "result": "D1 evidence v1",
	}), &submitted)
	if submitted.Status != "in_review" {
		t.Fatalf("D1 submit = %+v", submitted)
	}
	waitQuiet(t, conn)
	d1Gen := matrixGeneration(t, conn, d1.Id)
	if got := matrixReviewWakeCount(t, conn, d1.Id, d1Gen, dexProj.MainSessionID); got != 1 {
		t.Fatalf("Dex Main review wakes = %d, want 1", got)
	}
	for _, id := range []int64{recProj.MainSessionID, coderMain, helperMain, reviewerMain} {
		if got := matrixReviewWakeCount(t, conn, d1.Id, d1Gen, id); got != 0 {
			t.Fatalf("D1 review woke unrelated session %d (%d times)", id, got)
		}
	}

	// Recally Main (including an Automation bound to Recally Main) and the executor cannot accept a Dex Task.
	matrixExpectDenied(t, matrixTool(t, d, "coordinator", recProj.MainSessionID, "task_update", map[string]string{
		"id": d1.Key, "status": "done",
	}))
	matrixExpectDenied(t, matrixTool(t, d, coder.ID, d1Delivery, "task_update", map[string]string{
		"id": d1.Key, "status": "done",
	}))
	if detail := matrixTask(t, d, d1.Key); detail.Task.Status != api.TaskStatusInReview {
		t.Fatalf("denied acceptance changed D1: %+v", detail.Task)
	}
	denyBody := boundRoutine(recProj.MainSessionID, "task_update "+taskJSON(t, map[string]string{
		"id": d1.Key, "status": "done", "result": "cross-project-automation-approved",
	}))
	denyBody["projectId"] = recProj.ID
	var denyAutomation api.Automation
	d.must(t, http.MethodPost, "/api/bots/coordinator/automations", denyBody, &denyAutomation, http.StatusCreated)
	setBotSessionModel(t, d, "coordinator", recProj.MainSessionID, "tool")
	d.must(t, http.MethodPost, "/api/bots/coordinator/automations/"+denyAutomation.ID+"/run", nil, nil, http.StatusAccepted)
	waitQuiet(t, conn)
	setBotSessionModel(t, d, "coordinator", recProj.MainSessionID, "echo")
	if detail := matrixTask(t, d, d1.Key); detail.Task.Status != api.TaskStatusInReview || !matrixPtrString(detail.Task.AcceptanceResult, "D1 evidence v1") {
		t.Fatalf("cross-project automation accepted D1: %+v", detail.Task)
	}

	// Owner Main feedback returns D1 to in_progress without changing the Session or generation.
	var feedback tasktools.TaskEntryInfo
	matrixToolJSON(t, matrixTool(t, d, "coordinator", dexProj.MainSessionID, "task_post", map[string]string{
		"id": d1.Key, "content": "Matrix feedback for D1",
	}), &feedback)
	waitQuiet(t, conn)
	afterFeedback := matrixTask(t, d, d1.Key)
	if afterFeedback.Task.Status != api.TaskStatusInProgress || afterFeedback.Task.ResponsibleSessionId == nil ||
		*afterFeedback.Task.ResponsibleSessionId != d1Delivery || matrixGeneration(t, conn, d1.Id) != d1Gen {
		t.Fatalf("feedback changed Task identity: %+v", afterFeedback.Task)
	}
	matrixToolJSON(t, matrixTool(t, d, coder.ID, d1Delivery, "task_update", map[string]string{
		"id": d1.Key, "status": "in_review", "result": "D1 evidence v2",
	}), &submitted)
	if submitted.Status != "in_review" || submitted.AcceptanceResult != "D1 evidence v2" {
		t.Fatalf("D1 resubmit = %+v", submitted)
	}
	waitQuiet(t, conn)
	if got := matrixReviewWakeCount(t, conn, d1.Id, d1Gen, dexProj.MainSessionID); got != 2 {
		t.Fatalf("Dex Main review wakes after resubmit = %d, want 2", got)
	}
	for _, id := range []int64{recProj.MainSessionID, coderMain, helperMain, reviewerMain} {
		if got := matrixReviewWakeCount(t, conn, d1.Id, d1Gen, id); got != 0 {
			t.Fatalf("D1 resubmit review woke unrelated session %d (%d times)", id, got)
		}
	}

	// Reassignment fences the old Dex executor; the creator Bot is not the owner.
	d2Old := *d2.ResponsibleSessionId
	var reassigned api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+d2.Key, map[string]string{"assigneeBotId": reviewer.ID}, &reassigned)
	if reassigned.ResponsibleSessionId == nil || *reassigned.ResponsibleSessionId == d2Old || reassigned.OwnerBotId != "coordinator" {
		t.Fatalf("D2 reassign = %+v", reassigned)
	}
	d2Delivery := *reassigned.ResponsibleSessionId
	waitQuiet(t, conn)
	matrixExpectDenied(t, matrixTool(t, d, coder.ID, d2Old, "task_update", map[string]string{
		"id": d2.Key, "status": "in_review", "result": "stale executor",
	}))
	if detail := matrixTask(t, d, d2.Key); detail.Task.Status != api.TaskStatusInProgress || !matrixPtrInt64(detail.Task.ResponsibleSessionId, d2Delivery) {
		t.Fatalf("old executor submitted D2: %+v", detail.Task)
	}
	matrixToolJSON(t, matrixTool(t, d, reviewer.ID, d2Delivery, "task_update", map[string]string{
		"id": d2.Key, "status": "in_review", "result": "D2 after reassign",
	}), &submitted)
	if submitted.Status != "in_review" {
		t.Fatalf("D2 submit = %+v", submitted)
	}
	waitQuiet(t, conn)
	d2Gen := matrixGeneration(t, conn, d2.Id)
	if got := matrixReviewWakeCount(t, conn, d2.Id, d2Gen, dexProj.MainSessionID); got != 1 {
		t.Fatalf("Dex Main D2 review wakes = %d, want 1", got)
	}
	for _, id := range []int64{recProj.MainSessionID, coderMain, helperMain, reviewerMain} {
		if got := matrixReviewWakeCount(t, conn, d2.Id, d2Gen, id); got != 0 {
			t.Fatalf("D2 review woke unrelated session %d (%d times)", id, got)
		}
	}
	for _, tc := range []struct {
		botID string
		sid   int64
	}{{helper.ID, helperProj.Id}, {helper.ID, helperMain}} {
		matrixExpectDenied(t, matrixTool(t, d, tc.botID, tc.sid, "task_update", map[string]string{
			"id": d2.Key, "status": "done",
		}))
	}
	if detail := matrixTask(t, d, d2.Key); detail.Task.Status != api.TaskStatusInReview {
		t.Fatalf("non-owner creator accepted D2: %+v", detail.Task)
	}

	// Recally Task wakes only Recally Main.
	recDelivery := *recTask.ResponsibleSessionId
	matrixToolJSON(t, matrixTool(t, d, coder.ID, recDelivery, "task_update", map[string]string{
		"id": recTask.Key, "status": "in_review", "result": "Recally evidence",
	}), &submitted)
	waitQuiet(t, conn)
	recGen := matrixGeneration(t, conn, recTask.Id)
	if got := matrixReviewWakeCount(t, conn, recTask.Id, recGen, recProj.MainSessionID); got != 1 {
		t.Fatalf("Recally Main review wakes = %d, want 1", got)
	}
	for _, id := range []int64{dexProj.MainSessionID, coderMain, helperMain, reviewerMain} {
		if got := matrixReviewWakeCount(t, conn, recTask.Id, recGen, id); got != 0 {
			t.Fatalf("Recally review woke unrelated session %d (%d times)", id, got)
		}
	}

	// Standalone Task reassignment keeps the pinned owner Main and wakes only it.
	var standaloneMoved api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+noProject.Key, map[string]string{"assigneeBotId": reviewer.ID}, &standaloneMoved)
	if standaloneMoved.OwnerBotId != coder.ID || standaloneMoved.AssigneeBotId != reviewer.ID || standaloneMoved.ResponsibleSessionId == nil {
		t.Fatalf("standalone reassign = %+v", standaloneMoved)
	}
	noProjectDelivery := *standaloneMoved.ResponsibleSessionId
	waitQuiet(t, conn)
	matrixToolJSON(t, matrixTool(t, d, reviewer.ID, noProjectDelivery, "task_update", map[string]string{
		"id": noProject.Key, "status": "in_review", "result": "Standalone evidence",
	}), &submitted)
	waitQuiet(t, conn)
	noProjectGen := matrixGeneration(t, conn, noProject.Id)
	if got := matrixReviewWakeCount(t, conn, noProject.Id, noProjectGen, coderMain); got != 1 {
		t.Fatalf("standalone fixed owner wakes = %d, want 1", got)
	}
	for _, id := range []int64{reviewerMain, dexProj.MainSessionID, recProj.MainSessionID, helperMain} {
		if got := matrixReviewWakeCount(t, conn, noProject.Id, noProjectGen, id); got != 0 {
			t.Fatalf("standalone review woke unrelated session %d (%d times)", id, got)
		}
	}

	// Restart with the same data directory preserves ownership, acceptance subjects, workdirs and isolation.
	d.stop()
	_ = conn.Close()
	d = startDex(t, dataDir, "")
	conn = controlWriteDB(t, dataDir)
	waitQuiet(t, conn)

	for _, tc := range []struct {
		task       api.TaskSummary
		status     api.TaskStatus
		projectID  string
		ownerBotID string
		assignee   string
		workdir    string
		result     string
	}{
		{d1, api.TaskStatusInReview, dexProj.ID, "coordinator", coder.ID, d1Dir, "D1 evidence v2"},
		{d2, api.TaskStatusInReview, dexProj.ID, "coordinator", reviewer.ID, d2Dir, "D2 after reassign"},
		{recTask, api.TaskStatusInReview, recProj.ID, "coordinator", coder.ID, recDir, "Recally evidence"},
		{noProject, api.TaskStatusInReview, "", coder.ID, reviewer.ID, "", "Standalone evidence"},
	} {
		detail := matrixTask(t, d, tc.task.Key)
		if detail.Task.Status != tc.status || detail.Task.OwnerBotId != tc.ownerBotID || detail.Task.AssigneeBotId != tc.assignee ||
			!matrixProjectRef(detail.Task.ProjectId, tc.projectID) || !matrixPtrString(detail.Task.AcceptanceResult, tc.result) {
			t.Fatalf("task %s after restart = %+v", tc.task.Key, detail.Task)
		}
		if tc.workdir != "" {
			matrixAssertLocalWorkdir(t, detail.Task.Workdir, tc.workdir)
		}
	}
	afterRestartD1 := matrixTask(t, d, d1.Key)
	if len(afterRestartD1.Sessions) != 3 {
		t.Fatalf("restart lost linked tree: %+v", afterRestartD1.Sessions)
	}
	branch = matrixFindWorkBranch(t, d, "?projectId="+dexProj.ID+"&limit=100", d1.Key)
	for _, id := range []int64{d1Delivery, helperChildID, reviewerChildID} {
		if child := matrixWorkChild(branch, id); child.Session == nil {
			t.Fatalf("restart lost work child %d: %+v", id, branch)
		}
	}
	if got := matrixReviewWakeCount(t, conn, d1.Id, d1Gen, dexProj.MainSessionID); got != 2 {
		t.Fatalf("restart duplicated D1 wakes: %d", got)
	}
	if got := matrixReviewWakeCount(t, conn, d2.Id, d2Gen, dexProj.MainSessionID); got != 1 {
		t.Fatalf("restart duplicated D2 wakes: %d", got)
	}
	if got := matrixReviewWakeCount(t, conn, recTask.Id, recGen, recProj.MainSessionID); got != 1 {
		t.Fatalf("restart duplicated Recally wakes: %d", got)
	}
	if got := matrixReviewWakeCount(t, conn, noProject.Id, noProjectGen, coderMain); got != 1 {
		t.Fatalf("restart duplicated standalone wakes: %d", got)
	}

	matrixExpectDenied(t, matrixTool(t, d, "coordinator", recProj.MainSessionID, "task_update", map[string]string{
		"id": d1.Key, "status": "done",
	}))
	matrixExpectDenied(t, matrixTool(t, d, reviewer.ID, reviewerMain, "task_update", map[string]string{
		"id": noProject.Key, "status": "done",
	}))

	var accepted tasktools.TaskInfo
	matrixToolJSON(t, matrixTool(t, d, "coordinator", dexProj.MainSessionID, "task_update", map[string]string{
		"id": d1.Key, "status": "done",
	}), &accepted)
	if accepted.Status != "done" || accepted.AcceptanceResult != "D1 evidence v2" {
		t.Fatalf("Dex Main did not accept D1 = %+v", accepted)
	}
	matrixToolJSON(t, matrixTool(t, d, "coordinator", dexProj.MainSessionID, "task_update", map[string]string{
		"id": d2.Key, "status": "done",
	}), &accepted)
	if accepted.Status != "done" || accepted.AcceptanceResult != "D2 after reassign" {
		t.Fatalf("Dex Main did not accept D2 = %+v", accepted)
	}
	matrixToolJSON(t, matrixTool(t, d, "coordinator", recProj.MainSessionID, "task_update", map[string]string{
		"id": recTask.Key, "status": "done",
	}), &accepted)
	if accepted.Status != "done" || accepted.AcceptanceResult != "Recally evidence" {
		t.Fatalf("Recally Main did not accept Recally Task = %+v", accepted)
	}
	matrixToolJSON(t, matrixTool(t, d, coder.ID, coderMain, "task_update", map[string]string{
		"id": noProject.Key, "status": "done",
	}), &accepted)
	if accepted.Status != "done" || accepted.AcceptanceResult != "Standalone evidence" {
		t.Fatalf("fixed owner Main did not accept standalone Task = %+v", accepted)
	}
	waitQuiet(t, conn)

	// Standalone cross-Bot delegation without an open Main question still filters by root ownerBotId.
	delegatedRef := matrixSpawnChild(t, d, helper.ID, helperMain, map[string]any{
		"bot": reviewer.ID, "title": "Delegated Without Visible Main", "message": "delegated standalone hello",
		"provider": "faux", "modelId": "echo",
	})
	delegatedID := matrixChildID(t, delegatedRef)
	waitQuiet(t, conn)
	delegatedKey := fmt.Sprintf("%s:%d", reviewer.ID, delegatedID)
	delegatedBranch := matrixFindWorkBranch(t, d, "?ownerBotId="+helper.ID+"&limit=100", delegatedKey)
	if delegatedBranch.Root.BotId != reviewer.ID || delegatedBranch.Root.Session == nil || delegatedBranch.Root.Session.Id != delegatedID {
		t.Fatalf("ownerBotId=helper delegated branch = %+v", delegatedBranch)
	}
	var reviewerOwned api.WorkPage
	d.must(t, http.MethodGet, "/api/work/sessions?ownerBotId="+reviewer.ID+"&limit=100", nil, &reviewerOwned)
	for _, group := range [][]api.WorkBranch{reviewerOwned.Needs, reviewerOwned.Pinned, reviewerOwned.Active, reviewerOwned.Recent} {
		for _, b := range group {
			if b.Root.Key == delegatedKey {
				t.Fatalf("ownerBotId=reviewer unexpectedly returned helper-owned delegation: %+v", b)
			}
		}
	}
}

func matrixAutomation(t *testing.T, d *dex, botID, projectID, name string) api.Automation {
	t.Helper()
	var a api.Automation
	d.must(t, http.MethodPost, "/api/bots/"+botID+"/automations", map[string]any{
		"name": name, "prompt": `automation_report {"outcome":"unchanged","summary":"Matrix check"}`,
		"schedule": map[string]any{"kind": "every", "minutes": 60}, "timeZone": "UTC",
		"session": "new", "enabled": false, "projectId": projectID,
	}, &a, http.StatusCreated)
	return a
}

func TestIdentityMatrixAutomationProjectBoundaries(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDex(t, dataDir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dataDir)

	coder := matrixBot(t, d, "Shared Matrix Coder")
	dexProj := matrixProject(t, d, "Automation Dex", "", t.TempDir())
	recProj := matrixProject(t, d, "Automation Recally", "", t.TempDir())
	setBotSessionModel(t, d, "coordinator", recProj.MainSessionID, "echo")

	dexCoordinatorAuto := matrixAutomation(t, d, "coordinator", dexProj.ID, "Dex Coordinator Routine")
	dexCoderAuto := matrixAutomation(t, d, coder.ID, dexProj.ID, "Dex Coder Routine")
	_ = matrixAutomation(t, d, "coordinator", recProj.ID, "Recally Coordinator Routine")
	_ = matrixAutomation(t, d, coder.ID, recProj.ID, "Recally Coder Routine")

	var recCoderSession api.Session
	d.must(t, http.MethodPost, "/api/bots/"+coder.ID+"/sessions", map[string]any{"projectId": recProj.ID}, &recCoderSession, http.StatusCreated)
	setBotSessionModel(t, d, coder.ID, recCoderSession.Id, "echo")

	snapshot := func() ([4]int, map[string]string) {
		t.Helper()
		var counts [4]int
		for i, query := range []string{
			`SELECT count(*) FROM automation_runs`,
			`SELECT count(*) FROM submissions WHERE source = 'automation'`,
			`SELECT count(*) FROM sessions`,
			`SELECT count(*) FROM tasks`,
		} {
			counts[i] = count(t, conn, query)
		}
		rows := map[string]string{}
		for _, id := range []string{dexCoordinatorAuto.ID, dexCoderAuto.ID} {
			var name, prompt, projectID string
			var enabled, updatedAt int64
			if err := conn.QueryRowContext(t.Context(), `SELECT name, enabled, prompt, updated_at, coalesce(project_id, '') FROM automations WHERE id = ?`, id).
				Scan(&name, &enabled, &prompt, &updatedAt, &projectID); err != nil {
				t.Fatal(err)
			}
			rows[id] = fmt.Sprintf("%s|%d|%s|%d|%s", name, enabled, prompt, updatedAt, projectID)
		}
		return counts, rows
	}
	beforeCounts, beforeRows := snapshot()

	for _, tc := range []struct {
		name   string
		botID  string
		sid    int64
		autoID string
	}{
		{"coordinator-cross-project", "coordinator", recProj.MainSessionID, dexCoordinatorAuto.ID},
		{"coder-cross-project", coder.ID, recCoderSession.Id, dexCoderAuto.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listOut := matrixTool(t, d, tc.botID, tc.sid, "automation_list", map[string]any{})
			if !strings.HasPrefix(listOut, "tool: ") {
				t.Fatalf("automation_list failed: %s", listOut)
			}
			var listed struct {
				Automations []struct {
					ID string `json:"id"`
				} `json:"automations"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(listOut, "tool: ")), &listed); err != nil {
				t.Fatalf("automation_list result %q: %v", listOut, err)
			}
			for _, a := range listed.Automations {
				if a.ID == tc.autoID {
					t.Fatalf("cross-project automation_list leaked %s: %s", tc.autoID, listOut)
				}
			}
			for _, call := range []struct {
				name string
				args map[string]any
			}{
				{"automation_get", map[string]any{"id": tc.autoID}},
				{"automation_update", map[string]any{"id": tc.autoID, "enabled": true}},
				{"automation_run", map[string]any{"id": tc.autoID}},
			} {
				out := matrixTool(t, d, tc.botID, tc.sid, call.name, call.args)
				if strings.HasPrefix(out, "tool: ") {
					t.Fatalf("cross-project %s succeeded: %s", call.name, out)
				}
			}
		})
	}

	afterCounts, afterRows := snapshot()
	if afterCounts != beforeCounts {
		t.Fatalf("cross-project automation calls changed counts: before=%v after=%v", beforeCounts, afterCounts)
	}
	for id, row := range beforeRows {
		if afterRows[id] != row {
			t.Fatalf("cross-project automation calls changed automation %s: before=%q after=%q", id, row, afterRows[id])
		}
	}
}

func TestIdentityMatrixConvertedProfilesCLICompact(t *testing.T) {
	t.Parallel()
	f := startCompactFixture(t, false)

	// 1. Pre-conversion Bot profile, then convert THAT SAME Bot and continue the SAME CLI thread across conversion + manual Compact.
	var before apiBot
	f.d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "PreConversion", "provider": f.provider, "modelId": "codex-synth",
	}, &before, http.StatusCreated)
	var beforeMain sessionListItem
	f.d.must(t, http.MethodGet, "/api/bots/"+before.ID+"/sessions/main", nil, &beforeMain)
	beforePath := fmt.Sprintf("/api/bots/%s/sessions/%d", before.ID, beforeMain.ID)
	f.configureSession(t, beforePath)
	wBefore := f.d.watchPath(t, beforePath+"/events")
	f.sendOn(t, beforePath, wBefore, "before profile before", "reply:synth-thread-1:1")
	f.d.must(t, http.MethodPost, beforePath+"/compact", map[string]string{"id": uuid.NewV7().String(), "instructions": "keep"}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, wBefore)
	f.sendOn(t, beforePath, wBefore, "before profile after", "reply:synth-thread-1:2")
	st := f.stats(t)
	if len(st.Opens) != 1 || len(st.Compacts) != 1 || st.LockErrors != 0 {
		t.Fatalf("pre-conversion profile compact=%+v", st)
	}

	// Convert the SAME Bot with an active CLI binding and continue chatting + compacting on its converted Project Main.
	convertSource(t, f.d, before.ID)
	convertedSamePath := fmt.Sprintf("/api/bots/coordinator/sessions/%d", beforeMain.ID)
	wConvertedSame := f.d.watchPath(t, convertedSamePath+"/events")
	f.sendOn(t, convertedSamePath, wConvertedSame, "same bot after conversion", "reply:synth-thread-1:3")
	f.d.must(t, http.MethodPost, convertedSamePath+"/compact", map[string]string{"id": uuid.NewV7().String(), "instructions": "keep after convert"}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, wConvertedSame)
	f.sendOn(t, convertedSamePath, wConvertedSame, "same bot after convert compact", "reply:synth-thread-1:4")
	st = f.stats(t)
	// Conversion evicts the old handle once; post-conversion resume + manual Compact reuses that single converted handle (Opens=2, Compacts=2) and keeps synth-thread-1.
	if len(st.Opens) != 2 || len(st.Compacts) != 2 || st.LockErrors != 0 {
		t.Fatalf("same-bot across conversion compact=%+v", st)
	}

	// 2. Freshly converted Project Main (historical storage profile opened after conversion).
	convertedPath, wConverted := f.convertedMain(t)
	f.sendOn(t, convertedPath, wConverted, "converted before", "reply:synth-thread-2:5")
	f.d.must(t, http.MethodPost, convertedPath+"/compact", map[string]string{"id": uuid.NewV7().String(), "instructions": "keep"}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, wConverted)
	f.sendOn(t, convertedPath, wConverted, "converted after", "reply:synth-thread-2:6")
	st = f.stats(t)
	if len(st.Opens) != 3 || len(st.Compacts) != 3 || st.LockErrors != 0 {
		t.Fatalf("converted profile compact=%+v", st)
	}

	// 3. New Project Main on the shared Coordinator runtime.
	var newProject bot.Project
	f.d.must(t, http.MethodPost, "/api/projects", map[string]string{"name": "Matrix CLI Project"}, &newProject, http.StatusCreated)
	newPath := fmt.Sprintf("/api/bots/coordinator/sessions/%d", newProject.MainSessionID)
	f.configureSession(t, newPath)
	wNew := f.d.watchPath(t, newPath+"/events")
	f.sendOn(t, newPath, wNew, "new project before", "reply:synth-thread-3:7")
	f.d.must(t, http.MethodPost, newPath+"/compact", map[string]string{"id": uuid.NewV7().String(), "instructions": "keep"}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, wNew)
	f.sendOn(t, newPath, wNew, "new project after", "reply:synth-thread-3:8")
	st = f.stats(t)
	if len(st.Opens) != 4 || len(st.Compacts) != 4 || st.LockErrors != 0 {
		t.Fatalf("new project compact=%+v", st)
	}

	// 4. Ordinary Bot Main.
	plainPath, wPlain := f.botMain(t)
	f.sendOn(t, plainPath, wPlain, "plain bot before", "reply:synth-thread-4:9")
	f.d.must(t, http.MethodPost, plainPath+"/compact", map[string]string{"id": uuid.NewV7().String(), "instructions": "keep"}, nil, http.StatusAccepted)
	assertCompactionBoundary(t, wPlain)
	f.sendOn(t, plainPath, wPlain, "plain bot after", "reply:synth-thread-4:10")
	st = f.stats(t)
	if len(st.Opens) != 5 || len(st.Compacts) != 5 || len(st.Inputs) != 10 || st.LockErrors != 0 {
		t.Fatalf("plain Bot compact=%+v", st)
	}
	wantThreads := []string{
		"synth-thread-1", "synth-thread-1", "synth-thread-1", "synth-thread-1",
		"synth-thread-2", "synth-thread-2",
		"synth-thread-3", "synth-thread-3",
		"synth-thread-4", "synth-thread-4",
	}
	for i, want := range wantThreads {
		if st.Inputs[i].SessionID != want {
			t.Fatalf("input %d thread = %q, want %q (stats=%+v)", i, st.Inputs[i].SessionID, want, st)
		}
	}

	// 5. Project-scoped session_compact keeps one native conversation.
	var selfProject bot.Project
	f.d.must(t, http.MethodPost, "/api/projects", map[string]string{"name": "Matrix Self Compact"}, &selfProject, http.StatusCreated)
	selfPath := fmt.Sprintf("/api/bots/coordinator/sessions/%d", selfProject.MainSessionID)
	setBotSessionModel(t, f.d, "coordinator", selfProject.MainSessionID, "echo")
	wSelf := f.d.watchPath(t, selfPath+"/events")
	sendSelf := func(text string) {
		f.d.must(t, http.MethodPost, selfPath+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": text}, nil, http.StatusAccepted)
	}
	sendSelf("before self compact")
	wSelf.until(t, "native before compact", answered("echo: before self compact"))
	conn := taskResultDB(t, f.d.dataDir(t))
	executionID := func() int64 {
		var id int64
		if err := conn.QueryRowContext(t.Context(), `SELECT execution_id FROM sessions WHERE id = ?`, selfProject.MainSessionID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	beforeExecution := executionID()
	if beforeExecution <= 0 {
		t.Fatal("native Session has no execution conversation")
	}
	setBotSessionModel(t, f.d, "coordinator", selfProject.MainSessionID, "tool")
	sendSelf(`session_compact {"instructions":"keep matrix context"}`)
	wSelf.until(t, "project session_compact and boundary", func(tr *transcript) bool {
		toolDone, boundary := false, false
		for _, it := range tr.items {
			if it.Kind == "tool" && it.Name == "session_compact" && it.Status == "done" {
				toolDone = true
			}
			if it.Kind == "boundary" && it.Boundary == "compaction" {
				boundary = true
			}
		}
		return !tr.running && toolDone && boundary
	})
	setBotSessionModel(t, f.d, "coordinator", selfProject.MainSessionID, "echo")
	sendSelf("after self compact")
	wSelf.until(t, "native after compact", answered("echo: after self compact"))
	if afterExecution := executionID(); afterExecution != beforeExecution {
		t.Fatalf("session_compact reopened conversation: before=%d after=%d", beforeExecution, afterExecution)
	}
}

func matrixAssertSection(t *testing.T, d *dex, botID string, sessionID int64, section string, must, absent []string) string {
	t.Helper()
	out := taskTurnForBot(t, d, botID, sessionID, section)
	for _, marker := range must {
		if !strings.Contains(out, marker) {
			t.Fatalf("%s section missing %q: %s", section, marker, out)
		}
	}
	for _, marker := range absent {
		if strings.Contains(out, marker) {
			t.Fatalf("%s section leaked %q: %s", section, marker, out)
		}
	}
	return out
}

func TestIdentityMatrixPromptMemoryIsolation(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDex(t, dataDir, "")
	d.setModel(t, "echo")
	root := filepath.Join(dataDir, "memory")

	dexProj := matrixProject(t, d, "Memory Dex", "dex-only-instructions", t.TempDir())
	recProj := matrixProject(t, d, "Memory Recally", "recally-only-instructions", t.TempDir())
	writeFile(t, filepath.Join(root, "MEMORY.md"), "global-only-memory")
	writeFile(t, filepath.Join(root, "agents", "coordinator", "MEMORY.md"), "coordinator-only-memory")
	writeFile(t, filepath.Join(root, "agents", "project-"+dexProj.ID, "MEMORY.md"), "dex-only-memory")
	writeFile(t, filepath.Join(root, "agents", "project-"+recProj.ID, "MEMORY.md"), "recally-only-memory")

	const (
		convertedInstructions = "converted-only-instructions"
		plainInstructions     = "plain-only-instructions"
	)
	var source apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "Memory Convert Me", "provider": "faux", "modelId": "echo", "thinkingLevel": "off",
		"instructions": convertedInstructions,
	}, &source, http.StatusCreated)
	var sourceMain sessionListItem
	d.must(t, http.MethodGet, "/api/bots/"+source.ID+"/sessions/main", nil, &sourceMain)
	writeFile(t, filepath.Join(root, "agents", source.ID, "MEMORY.md"), "converted-profile-memory")
	setBotSessionModel(t, d, source.ID, sourceMain.ID, "section")
	matrixAssertSection(t, d, source.ID, sourceMain.ID, "instructions", []string{convertedInstructions}, []string{
		"dex-only-instructions", "recally-only-instructions", plainInstructions,
	})
	matrixAssertSection(t, d, source.ID, sourceMain.ID, "agent-memory", []string{"converted-profile-memory"}, []string{
		"dex-only-memory", "recally-only-memory", "plain-only-memory", "global-only-memory", "coordinator-only-memory",
	})
	converted := matrixConvertSource(t, d, source.ID)
	writeFile(t, filepath.Join(root, "agents", "project-"+converted.ID, "MEMORY.md"), "converted-new-folder-memory")

	var plain apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "Memory Plain Bot", "provider": "faux", "modelId": "echo", "thinkingLevel": "off",
		"instructions": plainInstructions,
	}, &plain, http.StatusCreated)
	plainMain := matrixMain(t, d, plain.ID)
	writeFile(t, filepath.Join(root, "agents", plain.ID, "MEMORY.md"), "plain-only-memory")

	allInstructions := []string{
		"dex-only-instructions", "recally-only-instructions", convertedInstructions, plainInstructions,
	}
	allPrivateMemory := []string{
		"global-only-memory", "coordinator-only-memory", "dex-only-memory", "recally-only-memory",
		"converted-profile-memory", "converted-new-folder-memory", "plain-only-memory",
	}
	without := func(values []string, drop ...string) []string {
		out := make([]string, 0, len(values))
		for _, value := range values {
			if !slices.Contains(drop, value) {
				out = append(out, value)
			}
		}
		return out
	}

	checkProject := func(botID string, sessionID int64, instructionsMarker, memoryMarker string) {
		t.Helper()
		out := matrixAssertSection(t, d, botID, sessionID, "instructions",
			[]string{instructionsMarker}, without(allInstructions, instructionsMarker))
		if strings.Count(out, instructionsMarker) != 1 {
			t.Fatalf("project instructions duplicated: %s", out)
		}
		matrixAssertSection(t, d, botID, sessionID, "agent-memory",
			[]string{memoryMarker}, without(allPrivateMemory, memoryMarker))
		matrixAssertSection(t, d, botID, sessionID, "memory", nil, allPrivateMemory)
	}

	setBotSessionModel(t, d, "coordinator", dexProj.MainSessionID, "section")
	checkProject("coordinator", dexProj.MainSessionID, "dex-only-instructions", "dex-only-memory")
	setBotSessionModel(t, d, "coordinator", recProj.MainSessionID, "section")
	checkProject("coordinator", recProj.MainSessionID, "recally-only-instructions", "recally-only-memory")

	// Converted Project Main uses Project instructions once and its historical profile memory.
	setBotSessionModel(t, d, "coordinator", sourceMain.ID, "section")
	out := matrixAssertSection(t, d, "coordinator", sourceMain.ID, "instructions",
		[]string{convertedInstructions}, without(allInstructions, convertedInstructions))
	if strings.Count(out, convertedInstructions) != 1 {
		t.Fatalf("converted instructions duplicated: %s", out)
	}
	matrixAssertSection(t, d, "coordinator", sourceMain.ID, "agent-memory",
		[]string{"converted-profile-memory"}, without(allPrivateMemory, "converted-profile-memory"))
	matrixAssertSection(t, d, "coordinator", sourceMain.ID, "memory", nil, allPrivateMemory)

	// Ordinary Bot sees only its own instructions, its own private index, and Global memory.
	setBotSessionModel(t, d, plain.ID, plainMain, "section")
	out = matrixAssertSection(t, d, plain.ID, plainMain, "instructions",
		[]string{plainInstructions}, without(allInstructions, plainInstructions))
	if strings.Count(out, plainInstructions) != 1 {
		t.Fatalf("plain Bot instructions duplicated: %s", out)
	}
	matrixAssertSection(t, d, plain.ID, plainMain, "agent-memory",
		[]string{"plain-only-memory"}, without(allPrivateMemory, "plain-only-memory"))
	matrixAssertSection(t, d, plain.ID, plainMain, "memory",
		[]string{"global-only-memory"}, without(allPrivateMemory, "global-only-memory"))
}

func matrixDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	slices.Sort(names)
	return names
}

func matrixAssertNoGit(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("%s gained a .git entry: %v", dir, err)
	}
}

func TestIdentityMatrixPinnedWorkdirAndNonGitDirectories(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDex(t, dataDir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dataDir)
	coder := matrixBot(t, d, "Workdir Coder")
	helper := matrixBot(t, d, "Workdir Helper")

	projectDir, pinnedDir, overrideDir, movedDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	proj := matrixProject(t, d, "Matrix Workdir Project", "", projectDir)
	pinnedBefore := matrixDirNames(t, pinnedDir)

	missing := filepath.Join(t.TempDir(), "must-not-be-created")
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"projectId": proj.ID, "assigneeBotId": coder.ID, "title": "Missing directory",
		"workdir": api.Workdir{RunnerID: "local", Path: missing},
	}, nil, http.StatusBadRequest)
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("invalid workdir was created: %v", err)
	}

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"projectId": proj.ID, "assigneeBotId": coder.ID, "title": "Pinned non-Git Task",
		"status": "in_progress", "workdir": api.Workdir{RunnerID: "local", Path: pinnedDir},
	}, &task, http.StatusCreated)
	waitQuiet(t, conn)
	delivery := *matrixTask(t, d, task.Key).Task.ResponsibleSessionId
	matrixAssertLocalWorkdir(t, matrixTask(t, d, task.Key).Task.Workdir, pinnedDir)
	deliverySession := matrixSession(t, d, coder.ID, delivery)
	if deliverySession.Cwd != pinnedDir || !matrixPtrString(deliverySession.RunnerId, "local") {
		t.Fatalf("delivery session environment = %+v", deliverySession)
	}

	// A non-Git Task directory runs real shell work without repository setup.
	bashOut := matrixTool(t, d, coder.ID, delivery, "bash", map[string]string{"command": "pwd"})
	if !strings.HasPrefix(bashOut, "tool: ") || !strings.Contains(bashOut, pinnedDir) {
		t.Fatalf("non-Git task pwd = %q", bashOut)
	}

	inheritedArgs := map[string]any{
		"bot": helper.ID, "title": "Inherited Matrix Child", "message": "inherited hello",
		"provider": "faux", "modelId": "echo",
	}
	inheritedRef := matrixSpawnChild(t, d, coder.ID, delivery, inheritedArgs)
	inheritedID := matrixChildID(t, inheritedRef)
	waitQuiet(t, conn)
	if got := matrixSession(t, d, helper.ID, inheritedID); got.Cwd != pinnedDir || !matrixPtrString(got.RunnerId, "local") || !matrixPtrInt64(got.ParentId, delivery) {
		t.Fatalf("inherited child = %+v", got)
	}
	if n := count(t, conn, `SELECT workdir_explicit FROM sessions WHERE id = ?`, inheritedID); n != 0 {
		t.Fatalf("inherited child workdir_explicit = %d, want 0", n)
	}

	explicitArgs := map[string]any{
		"bot": helper.ID, "title": "Explicit Matrix Child", "message": "explicit hello",
		"cwd": overrideDir, "provider": "faux", "modelId": "echo",
	}
	explicitRef := matrixSpawnChild(t, d, coder.ID, delivery, explicitArgs)
	explicitID := matrixChildID(t, explicitRef)
	waitQuiet(t, conn)
	if got := matrixSession(t, d, helper.ID, explicitID); got.Cwd != overrideDir || !matrixPtrString(got.RunnerId, "local") || !matrixPtrInt64(got.ParentId, delivery) {
		t.Fatalf("explicit child = %+v", got)
	}
	if n := count(t, conn, `SELECT workdir_explicit FROM sessions WHERE id = ?`, explicitID); n != 1 {
		t.Fatalf("explicit child workdir_explicit = %d, want 1", n)
	}
	if got := matrixSession(t, d, coder.ID, delivery); got.Cwd != pinnedDir {
		t.Fatalf("explicit child mutated delivery cwd: %+v", got)
	}

	// Changing the Project default never migrates an already pinned Task or its children.
	d.must(t, http.MethodPatch, "/api/projects/"+proj.ID, map[string]any{
		"workdir": map[string]string{"runnerId": "local", "path": movedDir},
	}, nil)
	matrixAssertLocalWorkdir(t, matrixTask(t, d, task.Key).Task.Workdir, pinnedDir)
	if got := matrixSession(t, d, coder.ID, delivery); got.Cwd != pinnedDir {
		t.Fatalf("project change migrated delivery cwd: %+v", got)
	}
	if got := matrixSession(t, d, helper.ID, inheritedID); got.Cwd != pinnedDir {
		t.Fatalf("project change migrated inherited child: %+v", got)
	}
	if got := matrixSession(t, d, helper.ID, explicitID); got.Cwd != overrideDir {
		t.Fatalf("project change rewrote explicit child: %+v", got)
	}

	// Restart preserves every pinned environment and creates or deletes no directories.
	d.stop()
	_ = conn.Close()
	d = startDex(t, dataDir, "")
	conn = controlWriteDB(t, dataDir)
	waitQuiet(t, conn)
	matrixAssertLocalWorkdir(t, matrixTask(t, d, task.Key).Task.Workdir, pinnedDir)
	if got := matrixSession(t, d, coder.ID, delivery); got.Cwd != pinnedDir || !matrixPtrString(got.TaskKey, task.Key) {
		t.Fatalf("delivery after restart = %+v", got)
	}
	if got := matrixSession(t, d, helper.ID, inheritedID); got.Cwd != pinnedDir {
		t.Fatalf("inherited child after restart = %+v", got)
	}
	if got := matrixSession(t, d, helper.ID, explicitID); got.Cwd != overrideDir {
		t.Fatalf("explicit child after restart = %+v", got)
	}
	for _, dir := range []string{projectDir, pinnedDir, overrideDir, movedDir} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("directory %s changed across run: info=%v err=%v", dir, info, err)
		}
		matrixAssertNoGit(t, dir)
	}
	if got := matrixDirNames(t, pinnedDir); !slices.Equal(got, pinnedBefore) {
		t.Fatalf("pinned non-Git directory entries changed: before=%v after=%v", pinnedBefore, got)
	}
}
