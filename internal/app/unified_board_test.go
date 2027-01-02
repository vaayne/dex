package app_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

func TestUserReadsOnlyTheVisibleBoardSnapshot(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, d.dataDir(t))

	// Given six Sessions with settled unread turns.
	var ids []int64
	var turns []string
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := range 6 {
		c := d.newSession(t)
		ids = append(ids, c.ID)
		turns = append(turns, d.send(t, c.ID, fmt.Sprintf("Board snapshot %d", i)))
		d.awaitIdle(t, c.ID)
		if _, err := conn.ExecContext(t.Context(), "UPDATE submissions SET settled_at = ? WHERE id = ?", base+int64(i), turns[i]); err != nil {
			t.Fatal(err)
		}
	}
	read := func(query string) api.WorkPage {
		var page api.WorkPage
		d.must(t, http.MethodGet, "/api/work/sessions"+query, nil, &page)
		return page
	}

	stream, disconnect := openTestSSE(t, d)
	if frame := readTestSSE(t, stream); frame != "event: ready\ndata: {}" {
		t.Fatalf("initial stream frame = %q", frame)
	}

	// When the user takes the page snapshot, the oldest Session is off-page.
	page := read("")
	if len(page.Recent) != 5 || len(page.Unread) != 5 || page.Remaining != 1 ||
		slices.ContainsFunc(page.Unread, func(row api.WorkUnread) bool { return row.Id == ids[0] }) {
		t.Fatalf("snapshot contains rows outside the visible page: %+v", page)
	}

	// A later failed settlement arrives for one visible Session before the write.
	next := d.send(t, ids[5], "New result after the snapshot")
	d.awaitIdle(t, ids[5])
	if _, err := conn.ExecContext(t.Context(), "UPDATE submissions SET status = 'unanswered', reason = 'failed' WHERE id = ?", next); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPost, "/api/work/seen", page.Unread, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, "/api/work/seen", page.Unread, nil, http.StatusNoContent)

	disconnect()
	reconnected, closeStream := openTestSSE(t, d)
	defer closeStream()
	if frame := readTestSSE(t, reconnected); frame != "event: ready\ndata: {}" {
		t.Fatalf("reconnect frame = %q", frame)
	}

	// Then re-reading after a reconnect finds exactly the hidden and newly failed turns.
	fresh := read("?unreadOnly=true")
	if len(fresh.Unread) != 2 || fresh.Unread[0].Id != ids[5] || fresh.Unread[1].Id != ids[0] ||
		fresh.Unread[0].SeenAt <= page.Unread[0].SeenAt {
		t.Fatalf("unexpected unread after replay: %+v (snapshot %+v)", fresh.Unread, page.Unread)
	}
	all := read("")
	if all.Recent[0].Root.Session.Id != ids[5] || all.Recent[1].Root.Session.Id != ids[4] {
		t.Fatalf("reading moved a settled row: %+v", all.Recent)
	}
}

func TestUserGetsOneGlobalBoardCountForDeliveryQuestionFailureAndHeldEvent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: time.Hour})
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	seedHistoricalHold(t, conn, "board-hold", "issue.opened", "issue", "2", "Set an owner")
	var delivery api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Review and question", "status": "in_progress", "assigneeBotId": "default",
	}, &delivery, http.StatusCreated)
	waitQuiet(t, conn)
	sid := *delivery.ResponsibleSessionId
	taskTool(t, d, sid, "task_update", map[string]string{
		"id": delivery.Key, "status": "in_review", "result": "Review evidence",
	})
	d.setModel(t, "tool")
	d.send(t, sid, askJSON)
	question := d.awaitQuestion(t, sid, "open")

	var automation automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Daily check", "prompt": "Check", "schedule": map[string]string{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "new", "enabled": true,
	}, &automation, http.StatusCreated)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO automation_runs(id,automation_id,status,reason,created_at)
		VALUES ('board-failed',?,'failed','not admitted',?)`, automation.ID, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}

	assertCount := func(want int) {
		t.Helper()
		var board api.BoardAttention
		var filtered api.WorkPage
		d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
		d.must(t, http.MethodGet, "/api/work/sessions?botId=default&q=no-matches&unreadOnly=true", nil, &filtered)
		if board.AttentionCount == nil || *board.AttentionCount != want || filtered.AttentionCount != want || len(filtered.Needs) != 0 {
			t.Fatalf("global counts: Board=%v, filtered=%+v, want %d", board.AttentionCount, filtered, want)
		}
	}

	// A delivery question and its review share the Task row. The failure and unassigned event each count once.
	assertCount(3)
	var page api.WorkPage
	d.must(t, http.MethodGet, "/api/work/sessions?pins="+delivery.Key, nil, &page)
	if len(page.Pinned) != 0 || !slices.ContainsFunc(page.Needs, func(branch api.WorkBranch) bool {
		return branch.Root.Key == delivery.Key &&
			branch.Root.Task != nil && branch.Root.Task.Status == api.TaskStatusInReview &&
			slices.ContainsFunc(branch.Children, func(child api.WorkItem) bool {
				return child.Session != nil && child.Session.Id == sid &&
					child.Session.Activity != nil && child.Session.Activity.State == api.SessionActivityStateAttention
			})
	}) {
		t.Fatalf("pinned Task must stay in Needs you: %+v", page)
	}
	d.must(t, http.MethodPost, "/api/work/seen", page.Unread, nil, http.StatusNoContent)
	assertCount(3)
	d.must(t, http.MethodPost, "/api/automations/results/board-failed/read", nil, nil)
	assertCount(3)
	d.must(t, http.MethodPost, "/api/automations/results/board-failed/dismiss", nil, nil)
	assertCount(2)
	d.must(t, http.MethodPost, "/api/events/held/board-hold/dismiss", nil, nil, http.StatusNoContent)
	assertCount(1)

	// Resolving the two business actions sends the same row back to Pinned.
	d.setModel(t, "echo")
	d.answer(t, sid, question.ID, "Investigate only", http.StatusAccepted)
	d.must(t, http.MethodPatch, "/api/tasks/"+delivery.Key, map[string]string{"status": "cancelled"}, nil)
	assertCount(0)
	d.must(t, http.MethodGet, "/api/work/sessions?pins="+delivery.Key, nil, &page)
	if len(page.Pinned) != 1 || page.Pinned[0].Root.Key != delivery.Key {
		t.Fatalf("handled Task did not return to Pinned: %+v", page)
	}
}

func TestUserSeesMainInBoardOnlyWhileAQuestionWaits(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	id := d.mainSession(t)
	shown := func() bool {
		var page api.WorkPage
		d.must(t, http.MethodGet, "/api/work/sessions", nil, &page)
		return slices.ContainsFunc(page.Needs, func(branch api.WorkBranch) bool {
			s := branch.Root.Session
			return s != nil && s.Id == id && s.Main
		})
	}
	if shown() {
		t.Fatal("idle Main appeared in Board")
	}
	d.send(t, id, askJSON)
	q := d.awaitQuestion(t, id, "open")
	if !shown() {
		t.Fatal("Main with an open question is missing")
	}
	d.answer(t, id, q.ID, "Investigate only", http.StatusAccepted)
	if shown() {
		t.Fatal("answered Main still appears in Board")
	}
}

func TestUserFiltersTasksAndWorkTreesByOwnerWithoutSeveringSubtrees(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var coder api.Bot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "Coder", "provider": "faux", "modelId": "echo",
	}, &coder, http.StatusCreated)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Delegated to Coder", "status": "ready", "assigneeBotId": coder.ID,
	}, &task, http.StatusCreated)
	// Confirm explicit owner_bot_id differs from assignee_bot_id (standalone Task owned by default).
	conn := controlWriteDB(t, d.dataDir(t))
	if _, err := conn.ExecContext(t.Context(), "UPDATE tasks SET owner_bot_id = 'default' WHERE number = ?", task.Number); err != nil {
		t.Fatal(err)
	}

	var tasksByOwner api.TaskList
	d.must(t, http.MethodGet, "/api/tasks?ownerBotId=default", nil, &tasksByOwner)
	if !slices.ContainsFunc(tasksByOwner.Tasks, func(row api.TaskSummary) bool { return row.Key == task.Key }) {
		t.Fatalf("GET /api/tasks?ownerBotId=default missing %s: %+v", task.Key, tasksByOwner.Tasks)
	}
	var tasksByCoderOwner api.TaskList
	d.must(t, http.MethodGet, "/api/tasks?ownerBotId="+coder.ID, nil, &tasksByCoderOwner)
	if slices.ContainsFunc(tasksByCoderOwner.Tasks, func(row api.TaskSummary) bool { return row.Key == task.Key }) {
		t.Fatalf("GET /api/tasks?ownerBotId=%s unexpectedly included %s", coder.ID, task.Key)
	}

	var workByOwner api.WorkPage
	d.must(t, http.MethodGet, "/api/work/sessions?ownerBotId=default", nil, &workByOwner)
	if !slices.ContainsFunc(workByOwner.Recent, func(br api.WorkBranch) bool {
		return br.Root.Key == task.Key && br.Root.Task != nil &&
			br.Root.Task.OwnerBotId != nil && *br.Root.Task.OwnerBotId == "default" &&
			br.Root.Task.AssigneeBotId != nil && *br.Root.Task.AssigneeBotId == coder.ID
	}) {
		t.Fatalf("GET /api/work/sessions?ownerBotId=default missing %s: %+v", task.Key, workByOwner.Recent)
	}
}

func TestUserKeepsBoardReviewOrderAfterEditingTaskTitles(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, d.dataDir(t))
	var tasks [2]api.TaskSummary
	for i := range tasks {
		d.must(t, http.MethodPost, "/api/tasks", map[string]string{
			"title": fmt.Sprintf("Review Board ordering %d", i), "status": "in_progress", "assigneeBotId": "default",
		}, &tasks[i], http.StatusCreated)
	}
	waitQuiet(t, conn)

	// Submit the newer task first. Review order follows entry time, not creation or list update time.
	for _, task := range []api.TaskSummary{tasks[1], tasks[0]} {
		var submitted struct {
			Status string `json:"status"`
		}
		taskToolJSON(t, d, *task.ResponsibleSessionId, "task_update", map[string]string{
			"id": task.Key, "status": "in_review", "result": "Review evidence",
		}, &submitted)
		if submitted.Status != "in_review" {
			t.Fatalf("did not enter review: %+v", submitted)
		}
	}
	assertOrder := func() {
		t.Helper()
		var page api.WorkPage
		d.must(t, http.MethodGet, "/api/work/sessions?q=Review+Board+ordering", nil, &page)
		if len(page.Needs) != 2 || page.Needs[0].Root.Key != tasks[1].Key || page.Needs[1].Root.Key != tasks[0].Key {
			t.Fatalf("review FIFO reordered: %+v", page.Needs)
		}
	}
	assertOrder()
	for _, task := range tasks {
		d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"title": task.Title + " (revised)"}, nil)
		assertOrder()
	}
}
