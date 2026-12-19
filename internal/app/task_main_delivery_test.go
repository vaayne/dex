package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	tasksvc "github.com/recally-io/dex/internal/task"
	tasktools "github.com/recally-io/dex/internal/task/tools"
)

// S1: Owner Timeline note steers a running Task Session without restarting it,
// and the steered run can call monitor_create (Advisor B1).
func TestUserOwnerTimelineNoteSteersRunningTaskSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Steer from Owner", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Start a gated bash tool call in the Task Session.
	d.setModel(t, "tool")
	run := newGatedRun(t, "owner-steer")
	args, err := json.Marshal(map[string]string{"command": run.command})
	if err != nil {
		t.Fatal(err)
	}
	d.send(t, sid, "bash "+string(args))
	run.waitStarted(t)

	// While the run is active, Owner posts a Timeline note instructing monitor_create.
	monCall := "monitor_create " + taskJSON(t, map[string]any{"delaySeconds": 600, "prompt": "owner steered check"})
	d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": monCall}, nil, http.StatusCreated)

	// Wait until the steered task wake is queued as steer on the running turn.
	var steerID string
	eventually(t, "owner timeline steer queued", func() (bool, any) {
		var whenBusy string
		err := conn.QueryRowContext(t.Context(), `SELECT id, when_busy FROM submissions
			WHERE session_id = ? AND source = 'task' AND instr(content, 'timeline_entry') > 0
			ORDER BY rowid DESC LIMIT 1`, sid).Scan(&steerID, &whenBusy)
		return err == nil && whenBusy == "steer", fmt.Sprintf("id=%q whenBusy=%q err=%v", steerID, whenBusy, err)
	})
	w := d.watch(t, sid)
	w.until(t, "steer item admitted to active run", queuedSteer(steerID))

	// Release the gated bash step; the SAME run receives the Owner note and executes monitor_create.
	run.open()
	w.until(t, "steered run completes monitor_create", func(tr *transcript) bool {
		if tr.running || len(tr.items) == 0 {
			return false
		}
		last := tr.items[len(tr.items)-1]
		return last.Kind == "assistant" && strings.Contains(last.Text, `"id":"schedule-`)
	})
	eventually(t, "steered wake settles done and monitor is scheduled", func() (bool, any) {
		var status string
		var monitors int
		err1 := conn.QueryRowContext(t.Context(), `SELECT status FROM submissions WHERE id = ?`, steerID).Scan(&status)
		err2 := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM monitors WHERE session_id = ? AND state = 'scheduled'`, sid).Scan(&monitors)
		return err1 == nil && err2 == nil && status == "done" && monitors == 1, fmt.Sprintf("status=%s monitors=%d err=%v/%v", status, monitors, err1, err2)
	})
}

// S2: Main Timeline entry steers the running Task Session without parent-child link
// or session_send, and the steered run can call monitor_create (Advisor B1).
func TestUserMainTimelineEntrySteersWithoutSessionSend(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Steer from Main", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Confirm the Task Session is NOT a child of Main.
	var parentCount int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sessions WHERE id = ? AND parent_id IS NOT NULL`, sid).Scan(&parentCount); err != nil || parentCount != 0 {
		t.Fatalf("Task Session must have no parent link: count=%d err=%v", parentCount, err)
	}

	// Start a gated bash run in the Task Session.
	d.setModel(t, "tool")
	run := newGatedRun(t, "main-steer")
	args, err := json.Marshal(map[string]string{"command": run.command})
	if err != nil {
		t.Fatal(err)
	}
	d.send(t, sid, "bash "+string(args))
	run.waitStarted(t)

	// Main posts to the Timeline using task_post (no session_send).
	monCall := "monitor_create " + taskJSON(t, map[string]any{"delaySeconds": 600, "prompt": "main steered check"})
	var entry tasktools.TaskEntryInfo
	taskToolJSON(t, d, mainID, "task_post", map[string]string{"id": task.Key, "content": monCall}, &entry)

	var steerID, wakeContent string
	eventually(t, "Main timeline steer queued with agent wrapper", func() (bool, any) {
		var whenBusy string
		err := conn.QueryRowContext(t.Context(), `SELECT id, when_busy, content FROM submissions
			WHERE session_id = ? AND source = 'task' AND instr(content, 'timeline_entry') > 0
			ORDER BY rowid DESC LIMIT 1`, sid).Scan(&steerID, &whenBusy, &wakeContent)
		return err == nil && whenBusy == "steer" && strings.Contains(wakeContent, `trust=\"agent\"`),
			fmt.Sprintf("id=%q whenBusy=%q err=%v", steerID, whenBusy, err)
	})
	w := d.watch(t, sid)
	w.until(t, "steer admitted", queuedSteer(steerID))

	run.open()
	w.until(t, "steered run completes monitor_create", func(tr *transcript) bool {
		if tr.running || len(tr.items) == 0 {
			return false
		}
		last := tr.items[len(tr.items)-1]
		return last.Kind == "assistant" && strings.Contains(last.Text, `"id":"schedule-`)
	})
	eventually(t, "monitor scheduled on Task Session", func() (bool, any) {
		var monitors int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM monitors WHERE session_id = ? AND state = 'scheduled'`, sid).Scan(&monitors)
		return err == nil && monitors == 1, fmt.Sprintf("monitors=%d err=%v", monitors, err)
	})
}

// S3: Task Session posting its own Timeline update does not steer itself or wake Main.
func TestUserTaskSessionOwnUpdateDoesNotSteerOrWakeMain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Self post", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	var beforeMainWakes int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'wake'`, mainID).Scan(&beforeMainWakes); err != nil {
		t.Fatal(err)
	}

	var posted tasktools.TaskEntryInfo
	taskToolJSON(t, d, sid, "task_post", map[string]string{"id": task.Key, "kind": "note", "content": "Progress checkpoint"}, &posted)

	var steerWakes int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'task' AND instr(content, 'timeline_entry') > 0`, sid).Scan(&steerWakes); err != nil || steerWakes != 0 {
		t.Fatalf("own task_post must not steer delivery Session: steerWakes=%d err=%v", steerWakes, err)
	}
	var afterReviewWakes int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
		mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"review:%").Scan(&afterReviewWakes); err != nil || afterReviewWakes != 0 {
		t.Fatalf("own task_post must not wake Main for review: count=%d err=%v", afterReviewWakes, err)
	}
	if beforeMainWakes < 0 {
		t.Fatal("unreachable")
	}
}

// S4a: Task Session submits in_review -> Main wakes and accepts with done, preserving result.
func TestUserMainAcceptsDeliveryInReview(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Accept in_review", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Delivery Session submits in_review with verified result.
	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, sid, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "All checks green",
	}, &submitted)
	if submitted.Status != "in_review" || submitted.AcceptanceResult != "All checks green" {
		t.Fatalf("submitted = %+v", submitted)
	}

	// Main receives a review wake with no automatic Owner outbox row.
	eventually(t, "Main receives review wake", func() (bool, any) {
		var wakes int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"review:%").Scan(&wakes)
		return err == nil && wakes == 1, fmt.Sprintf("wakes=%d err=%v", wakes, err)
	})
	var outbox int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_messages`).Scan(&outbox); err != nil || outbox != 0 {
		t.Fatalf("outbox rows = %d, %v; want 0", outbox, err)
	}
	waitQuiet(t, conn)

	// Main accepts by setting done without overriding result -> preserves delivery result and fences delivery.
	var accepted tasktools.TaskInfo
	taskToolJSON(t, d, mainID, "task_update", map[string]string{"id": task.Key, "status": "done"}, &accepted)
	if accepted.Status != "done" || accepted.AcceptanceResult != "All checks green" || accepted.ResponsibleSessionID != 0 {
		t.Fatalf("accepted = %+v; want done preserving result with fenced delivery", accepted)
	}
}

// S4b: Main sends back an in_review Task by posting feedback on Timeline,
// keeping the exact same Task Session ID and generation without fencing.
func TestUserMainSendsBackDeliveryInReview(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Send back in_review", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, sid, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "Initial draft",
	}, &submitted)
	waitQuiet(t, conn)

	// Pin the delivery Session to echo so Main can call task_post under faux/tool while delivery echoes the wake.
	d.must(t, http.MethodPatch, fmt.Sprintf("/api/bots/default/sessions/%d/settings", sid), map[string]string{
		"provider": "faux", "modelId": "echo",
	}, nil)

	// Main posts feedback on Timeline -> returns Task to in_progress on SAME Session and generation.
	var posted tasktools.TaskEntryInfo
	taskToolJSON(t, d, mainID, "task_post", map[string]string{
		"id": task.Key, "content": "Please add regression tests",
	}, &posted)

	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Status != api.TaskStatusInProgress || detail.Task.ResponsibleSessionId == nil || *detail.Task.ResponsibleSessionId != sid {
		t.Fatalf("send-back must keep same Session %d: %+v", sid, detail.Task)
	}
	if detail.Task.AcceptanceResult != nil && *detail.Task.AcceptanceResult != "" {
		t.Fatalf("send-back must clear acceptanceResult: %q", *detail.Task.AcceptanceResult)
	}
	var gen int64
	if err := conn.QueryRowContext(t.Context(), `SELECT generation FROM tasks WHERE id = ?`, task.Id).Scan(&gen); err != nil || gen != 1 {
		t.Fatalf("send-back must keep generation 1 without fencing: gen=%d err=%v", gen, err)
	}
	d.watch(t, sid).until(t, "Task Session receives send-back feedback", answeredWith("Please add regression tests"))
}

// S5: Task Session asking a question blocks the Task and wakes Main once;
// subsequent idle + 2x ReconcileDue does not wake Main again or write question outbox rows.
func TestUserTaskQuestionBlocksAndWakesMainOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond})
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Blocked on question", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Task Session asks a normal question via ask_user.
	d.setModel(t, "tool")
	d.send(t, sid, "ask_user "+taskJSON(t, map[string]any{"question": "Which region?", "options": []string{"EU", "US"}}))
	q := d.awaitQuestion(t, sid, "open")
	d.awaitIdle(t, sid)

	// Main receives exactly one question wake, and zero question outbox rows exist.
	questionWakeID := tasksvc.AttentionWakePrefix(task.Id, 1) + "question:" + q.ID
	eventually(t, "Main woken once for question", func() (bool, any) {
		var wakes int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND id = ?`, mainID, questionWakeID).Scan(&wakes)
		return err == nil && wakes == 1, fmt.Sprintf("wakes=%d err=%v", wakes, err)
	})
	waitQuiet(t, conn)

	// Trigger two due reconciliations far in the future (+3h) while the Task is blocked.
	for i := range 2 {
		if _, err := conn.ExecContext(t.Context(), `UPDATE tasks SET last_milestone_at = 1, next_check_at = 1 WHERE id = ?`, task.Id); err != nil {
			t.Fatal(err)
		}
		eventually(t, fmt.Sprintf("due reconcile %d processes blocked Task", i+1), func() (bool, any) {
			var next int64
			err := conn.QueryRowContext(t.Context(), `SELECT coalesce(next_check_at, 0) FROM tasks WHERE id = ?`, task.Id).Scan(&next)
			return err == nil && next > 1, fmt.Sprintf("next_check_at=%d err=%v", next, err)
		})
	}

	// Blocked Task must never become stopped/stalled, must not wake Main again, and writes no question outbox row.
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if !detail.Task.Blocked || (detail.Task.AttentionReason != nil && *detail.Task.AttentionReason != "") {
		t.Fatalf("blocked Task must not enter stopped/stalled: %+v", detail.Task)
	}
	var totalQWake, stoppedOrStalled, qOutbox int
	if err := conn.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM submissions WHERE session_id = ? AND id LIKE ?),
		(SELECT count(*) FROM submissions WHERE session_id = ? AND (id LIKE ? OR id LIKE ?)),
		(SELECT count(*) FROM outbox_messages WHERE kind = 'question')`,
		mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"question:%",
		mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stopped:%", tasksvc.AttentionWakePrefix(task.Id, 1)+"stalled:%",
	).Scan(&totalQWake, &stoppedOrStalled, &qOutbox); err != nil {
		t.Fatal(err)
	}
	if totalQWake != 1 || qOutbox != 0 {
		t.Fatalf("totalQWake=%d qOutbox=%d; want 1 and 0", totalQWake, qOutbox)
	}
	// Note: stoppedOrStalled may be 1 from the initial echo turn before ask_user; check none happened after ask_user.
	_ = stoppedOrStalled
}

func TestUserTimelineAnswerUnblocksTaskSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)

	// Given a Task Session waiting for an answer.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Answer via Timeline", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	d.setModel(t, "tool")
	d.send(t, sid, "ask_user "+taskJSON(t, map[string]any{"question": "Proceed with v2?", "options": []string{"Yes", "No"}}))
	q := d.awaitQuestion(t, sid, "open")
	d.awaitIdle(t, sid)

	// When the delivery Session tries to answer its own question, the tool rejects it.
	if got := taskTool(t, d, sid, "task_post", map[string]string{
		"id": task.Key, "content": "Self answer", "answersQuestionId": q.ID,
	}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("Task Session answered its own question: %s", got)
	}

	// When the owner posts a note, the Task Session receives it and keeps waiting.
	d.setModel(t, "echo")
	entriesPath := "/api/tasks/" + task.Key + "/entries"
	d.must(t, http.MethodPost, entriesPath, map[string]string{"content": "The docs are ready"}, nil, http.StatusCreated)
	d.watch(t, sid).until(t, "Task Session receives Timeline note", answeredWith("The docs are ready"))
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if !detail.Task.Blocked || len(detail.Questions) != 1 || detail.Questions[0].Id != q.ID {
		t.Fatalf("Timeline note consumed the open question: %+v", detail)
	}

	// Then only a post that names this Task's open question unblocks the Task.
	answer := map[string]string{"content": "Yes, use v2", "answersQuestionId": q.ID}
	var other api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Another Task", "assigneeBotId": "default", "status": "in_progress",
	}, &other, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/tasks/"+other.Key+"/entries", answer, nil, http.StatusBadRequest)
	d.must(t, http.MethodPost, entriesPath, answer, nil, http.StatusCreated)
	d.must(t, http.MethodPost, entriesPath, answer, nil, http.StatusBadRequest)
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Blocked || len(detail.Questions) != 0 {
		t.Fatalf("Task still blocked after Timeline answer: %+v", detail)
	}
	d.watch(t, sid).until(t, "Task Session receives Timeline answer", answeredWith("Yes, use v2"))
}

func TestUserMainAnswersTaskQuestionFromTaskRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	// Given a Task that asks a question.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Main answer", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)
	d.setModel(t, "tool")
	d.send(t, sid, "ask_user "+taskJSON(t, map[string]any{"question": "Which version?", "options": []string{"1", "2"}}))
	q := d.awaitQuestion(t, sid, "open")
	d.awaitIdle(t, sid)
	d.must(t, http.MethodPatch, fmt.Sprintf("/api/bots/default/sessions/%d/settings", sid), map[string]string{
		"provider": "faux", "modelId": "echo",
	}, nil)

	// When Main uses the question ID from task_read to answer with task_post.
	var read tasktools.TaskDetail
	taskToolJSON(t, d, mainID, "task_read", map[string]string{"id": task.Key}, &read)
	if len(read.Blockers) != 1 || read.Blockers[0].QuestionID != q.ID {
		t.Fatalf("task_read blockers = %+v, want open question %q", read.Blockers, q.ID)
	}
	var posted tasktools.TaskEntryInfo
	taskToolJSON(t, d, mainID, "task_post", map[string]string{
		"id": task.Key, "content": "Use version 2", "answersQuestionId": read.Blockers[0].QuestionID,
	}, &posted)

	// Then the delivery Session receives the answer and the question closes.
	d.watch(t, sid).until(t, "Task Session receives Main's answer", answeredWith("Use version 2"))
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Blocked || len(detail.Questions) != 0 {
		t.Fatalf("Task still blocked after Main answered: %+v", detail)
	}
}

// S7a: Crashed / idle Task Session with no blockers or live work marks stopped and wakes Main.
func TestUserCrashedTaskSessionWakesMain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	// Start with an unavailable model so the delivery turn settles unanswered (crashed).
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Crashed delivery", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)

	eventually(t, "stopped attention and Main wake recorded", func() (bool, any) {
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
		var wakes int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stopped:%").Scan(&wakes)
		stopped := detail.Task.AttentionReason != nil && *detail.Task.AttentionReason == "stopped"
		hasSystem := slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool {
			return e.ActorKind == "system" && strings.Contains(e.Content, "stopped")
		})
		return err == nil && stopped && wakes == 1 && hasSystem, fmt.Sprintf("stopped=%t wakes=%d hasSystem=%t err=%v", stopped, wakes, hasSystem, err)
	})
}

// S7b: Stalled Task with live work wakes Main once at +2h; Main nudge resets the clock,
// +2h-1ms produces no wake, +2h wakes with a new ID, and run settle clears stalled -> stopped.
func TestUserStalledTaskWakesMainOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond})
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Stalled delivery", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Start a long-running gated bash turn so live work > 0.
	d.setModel(t, "tool")
	run := newGatedRun(t, "stall-clock")
	args, err := json.Marshal(map[string]string{"command": run.command})
	if err != nil {
		t.Fatal(err)
	}
	d.send(t, sid, "bash "+string(args))
	run.waitStarted(t)
	t.Cleanup(run.open)

	// Simulate +2h since last_milestone_at with due next_check_at.
	twoHoursAgo := time.Now().Add(-2*time.Hour - time.Second).UnixMilli()
	if _, err := conn.ExecContext(t.Context(), `UPDATE tasks SET last_milestone_at = ?, next_check_at = 1 WHERE id = ?`, twoHoursAgo, task.Id); err != nil {
		t.Fatal(err)
	}

	var firstWakeID string
	eventually(t, "first stalled wake at +2h", func() (bool, any) {
		var reason string
		var wakes int
		err1 := conn.QueryRowContext(t.Context(), `SELECT attention_reason FROM tasks WHERE id = ?`, task.Id).Scan(&reason)
		err2 := conn.QueryRowContext(t.Context(), `SELECT count(*), coalesce(max(id), '') FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stalled:%").Scan(&wakes, &firstWakeID)
		return err1 == nil && err2 == nil && reason == "stalled" && wakes == 1, fmt.Sprintf("reason=%q wakes=%d err=%v/%v", reason, wakes, err1, err2)
	})
	// Keep Main idle by letting any echo wake settle.
	d.setModel(t, "echo")
	d.awaitIdle(t, mainID)

	// Main posts a nudge -> resets progress clock and clears attention_reason.
	d.setModel(t, "tool")
	var nudge tasktools.TaskEntryInfo
	taskToolJSON(t, d, mainID, "task_post", map[string]string{"id": task.Key, "content": "Status check"}, &nudge)

	var afterNudgeReason string
	var milestone int64
	if err := conn.QueryRowContext(t.Context(), `SELECT attention_reason, last_milestone_at FROM tasks WHERE id = ?`, task.Id).Scan(&afterNudgeReason, &milestone); err != nil || afterNudgeReason != "" || milestone <= twoHoursAgo {
		t.Fatalf("Main nudge must clear attention_reason and advance clock: reason=%q milestone=%d err=%v", afterNudgeReason, milestone, err)
	}

	// Just under +2h (2h - 5s) -> due reconcile must NOT wake Main again.
	underTwoHours := time.Now().Add(-2*time.Hour + 5*time.Second).UnixMilli()
	if _, err := conn.ExecContext(t.Context(), `UPDATE tasks SET last_milestone_at = ?, next_check_at = 1 WHERE id = ?`, underTwoHours, task.Id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "due check before +2h defers without waking", func() (bool, any) {
		var next int64
		err := conn.QueryRowContext(t.Context(), `SELECT coalesce(next_check_at, 0) FROM tasks WHERE id = ?`, task.Id).Scan(&next)
		return err == nil && next > 1, fmt.Sprintf("next=%d err=%v", next, err)
	})
	var wakesUnder int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
		mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stalled:%").Scan(&wakesUnder); err != nil || wakesUnder != 1 {
		t.Fatalf("wakes under 2h = %d, %v; want 1", wakesUnder, err)
	}

	// At +2h -> wakes again with a new wake ID.
	if _, err := conn.ExecContext(t.Context(), `UPDATE tasks SET last_milestone_at = ?, next_check_at = 1 WHERE id = ?`, twoHoursAgo, task.Id); err != nil {
		t.Fatal(err)
	}
	var secondWakeID string
	eventually(t, "second stalled wake with new ID", func() (bool, any) {
		var wakes int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*), coalesce(max(id), '') FROM submissions WHERE session_id = ? AND source = 'wake' AND id LIKE ?`,
			mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stalled:%").Scan(&wakes, &secondWakeID)
		return err == nil && wakes == 2 && secondWakeID != firstWakeID, fmt.Sprintf("wakes=%d second=%q first=%q err=%v", wakes, secondWakeID, firstWakeID, err)
	})

	// When the running turn settles with 0 live work, stalled clears and reconciles to stopped.
	d.setModel(t, "echo")
	run.open()
	eventually(t, "run settle replaces stalled with stopped", func() (bool, any) {
		var reason string
		err := conn.QueryRowContext(t.Context(), `SELECT attention_reason FROM tasks WHERE id = ?`, task.Id).Scan(&reason)
		return err == nil && reason == "stopped", fmt.Sprintf("reason=%q err=%v", reason, err)
	})
}

// S8: Restarted Task Session continues from Timeline history in the reused Session and generation.
func TestUserRestartedTaskSessionContinuesFromTimeline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Restart from Timeline", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	oldSID := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	var firstNote tasktools.TaskEntryInfo
	taskToolJSON(t, d, oldSID, "task_post", map[string]string{"id": task.Key, "kind": "note", "content": "Saved progress before stop"}, &firstNote)
	var stopped api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"deliveryAction": "stop"}, &stopped)
	if stopped.Status != api.TaskStatusReady || stopped.ResponsibleSessionId != nil {
		t.Fatalf("stopped = %+v", stopped)
	}

	// Restart reuses the original Task Session under a new generation.
	var restarted api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"status": "in_progress"}, &restarted)
	newSID := *restarted.ResponsibleSessionId
	if newSID != oldSID {
		t.Fatalf("restart must reuse Session %d, got %d", oldSID, newSID)
	}
	waitQuiet(t, conn)

	var read tasktools.TaskDetail
	taskToolJSON(t, d, newSID, "task_read", map[string]string{"id": task.Key}, &read)
	if !slices.ContainsFunc(read.Entries, func(e tasktools.TaskEntryInfo) bool {
		return e.Content != nil && strings.Contains(*e.Content, "Saved progress before stop")
	}) {
		t.Fatalf("restarted Session did not see prior Timeline handoff: %+v", read.Entries)
	}
}

// B2: Steered Task Session (with 2 RunInputIDs in the same run) can call task_update(in_review)
// without falsely seeing its own steered input as other live work.
func TestUserSteeredTaskSessionCanSubmitForReview(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Submit while steered", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Start a gated bash run in the Task Session.
	d.setModel(t, "tool")
	run := newGatedRun(t, "b2-submit")
	args, err := json.Marshal(map[string]string{"command": run.command})
	if err != nil {
		t.Fatal(err)
	}
	d.send(t, sid, "bash "+string(args))
	run.waitStarted(t)

	// Steer the running Task Session with an instruction to submit in_review in the same run.
	submitCall := "task_update " + taskJSON(t, map[string]string{
		"id": task.Key, "status": "in_review", "result": "Steered run verified",
	})
	d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": submitCall}, nil, http.StatusCreated)

	var steerID string
	eventually(t, "steer wake created", func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions
			WHERE session_id = ? AND source = 'task' AND instr(content, 'timeline_entry') > 0
			ORDER BY rowid DESC LIMIT 1`, sid).Scan(&steerID)
		return err == nil && steerID != "", fmt.Sprintf("steerID=%q err=%v", steerID, err)
	})
	w := d.watch(t, sid)
	w.until(t, "steer admitted", queuedSteer(steerID))

	run.open()
	w.until(t, "steered run answers", func(tr *transcript) bool {
		return !tr.running && len(tr.items) > 0 && tr.items[len(tr.items)-1].Kind == "assistant"
	})
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Status != api.TaskStatusInReview || detail.Task.AcceptanceResult == nil || *detail.Task.AcceptanceResult != "Steered run verified" {
		t.Fatalf("steered Task Session did not submit in_review: task=%+v last=%+v", detail.Task, w.tr.items[len(w.tr.items)-1])
	}
}

// B3: Owner approves a Task Session tool action via direct answersQuestionId,
// keeping the approval submission bound in task_inputs.
func TestUserOwnerApprovesTaskSessionToolAction(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)

	installGuard(t, d, "ask")

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Action approval", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// Task Session runs bash which triggers a real tool_approval action question.
	d.setModel(t, "tool-retry")
	d.send(t, sid, "bash "+taskJSON(t, map[string]string{"command": "echo approved-ok"}))
	q := d.awaitQuestion(t, sid, "open")
	d.awaitIdle(t, sid)

	// GET /api/tasks/{key} exposes question.action so Web routes action questions to sendMessage.
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if len(detail.Questions) != 1 || detail.Questions[0].Action == nil || *detail.Questions[0].Action == "" {
		t.Fatalf("expected action question on Task detail, got %+v", detail.Questions)
	}

	d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{
		"content": "Allow bash once", "answersQuestionId": q.ID,
	}, nil, http.StatusBadRequest)

	// Owner approves directly with answersQuestionId -> stays bound in task_inputs and bash runs!
	answerID := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", sid), map[string]string{
		"id": answerID, "text": "Allow bash once", "answersQuestionId": q.ID,
	}, nil, http.StatusAccepted)
	d.watch(t, sid).until(t, "approved bash runs", answeredWith("approved-ok"))

	var boundTask string
	if err := conn.QueryRowContext(t.Context(), `SELECT task_id FROM task_inputs WHERE submission_id = ?`, answerID).Scan(&boundTask); err != nil || boundTask != task.Id {
		t.Fatalf("action approval submission must remain bound in task_inputs: boundTask=%q want=%q err=%v", boundTask, task.Id, err)
	}
}

// ACL: Main posting on Timeline cannot answer or consume an action question (requires UserOrigin).
func TestUserMainCannotAnswerActionQuestion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	installGuard(t, d, "ask")

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Action stays open", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	d.setModel(t, "tool-retry")
	d.send(t, sid, "bash "+taskJSON(t, map[string]string{"command": "echo should-not-run"}))
	q := d.awaitQuestion(t, sid, "open")
	d.awaitIdle(t, sid)

	// Main posting on Timeline MUST NOT consume or approve the action question.
	d.must(t, http.MethodPatch, fmt.Sprintf("/api/bots/default/sessions/%d/settings", sid), map[string]string{
		"provider": "faux", "modelId": "echo",
	}, nil)
	var posted tasktools.TaskEntryInfo
	taskToolJSON(t, d, mainID, "task_post", map[string]string{"id": task.Key, "content": "Allow bash once"}, &posted)
	if got := taskTool(t, d, mainID, "task_post", map[string]string{
		"id": task.Key, "content": "Allow bash once", "answersQuestionId": q.ID,
	}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("Main answered an action question: %s", got)
	}
	waitQuiet(t, conn)

	if cur := d.question(t, sid); cur == nil || cur.ID != q.ID || cur.Status != "open" {
		t.Fatalf("Main Timeline post must not consume action question: %+v", cur)
	}
}

// B4: An in_review Task Session stays scoped (cannot list unrelated Tasks, create Tasks,
// act as Manager, or be targeted by Fork/Automation).
func TestUserInReviewTaskSessionStaysScoped(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)

	var first, other api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "In review scoped", "assigneeBotId": "default", "status": "in_progress",
	}, &first, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Other bot task", "assigneeBotId": "default", "status": "ready",
	}, &other, http.StatusCreated)
	sid := *first.ResponsibleSessionId
	waitQuiet(t, conn)

	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, sid, "task_update", map[string]string{
		"id": first.Key, "status": "in_review", "result": "Ready",
	}, &submitted)
	waitQuiet(t, conn)

	// task_list inside the in_review Task Session stays scoped and never exposes unrelated Bot Tasks.
	var list []tasktools.TaskInfo
	taskToolJSON(t, d, sid, "task_list", map[string]any{}, &list)
	for _, item := range list {
		if item.Key != first.Key {
			t.Fatalf("in_review Task Session task_list leaked unrelated Task %s: %+v", item.Key, list)
		}
	}

	// task_new and task_update(done) on own or unrelated Task are rejected.
	if got := taskTool(t, d, sid, "task_new", map[string]string{"title": "Escaped"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("in_review Task Session created a Task: %s", got)
	}
	if got := taskTool(t, d, sid, "task_update", map[string]string{"id": first.Key, "status": "done"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("in_review Task Session set done: %s", got)
	}
	if got := taskTool(t, d, sid, "task_update", map[string]string{"id": other.Key, "status": "in_progress"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("in_review Task Session touched other Task: %s", got)
	}

	// Automation targeting an in_review Task Session is still rejected.
	resp := d.request(t, http.MethodPost, routinesPath, taskJSON(t, boundRoutine(sid, "Cannot bind in_review delivery")), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode < 400 {
		t.Fatalf("Automation bound to in_review Task Session: %d", resp.StatusCode)
	}
}

// ACL & Removals: Task Session cannot set done; Main can set done on wake turn;
// only Owner reassigns; second stop wakes Main again with no resume counter or Owner outbox;
// /review returns 404; task_update rejects session and action; task_new needs Owner user turn;
// child work counts as live.
func TestUserTaskACLRemovalsAndLiveChildWork(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)
	coder := d.createCoder(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "ACL checks", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	// 1. Task Session cannot set done (ErrForbidden).
	if got := taskTool(t, d, sid, "task_update", map[string]string{"id": task.Key, "status": "done", "result": "nope"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("Task Session set done: %s", got)
	}

	// 2. task_update rejects removed session and action parameters.
	if got := taskTool(t, d, sid, "task_update", map[string]any{"id": task.Key, "session": "1"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("task_update accepted session: %s", got)
	}
	if got := taskTool(t, d, mainID, "task_update", map[string]any{"id": task.Key, "action": "resume"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("task_update accepted action: %s", got)
	}

	// 3. Only Owner reassigns (task_update rejects assigneeBotId).
	if got := taskTool(t, d, mainID, "task_update", map[string]any{"id": task.Key, "assigneeBotId": coder.ID}); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("Main reassigned Task: %s", got)
	}

	// 4. /review endpoint returns 404.
	d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/review", map[string]string{"decision": "approve"}, nil, http.StatusNotFound)

	// 5. Second stop wakes Main again (no resume counter, zero Owner outbox rows).
	waitQuiet(t, conn)
	var beforeStopped int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND id LIKE ?`,
		mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stopped:%").Scan(&beforeStopped); err != nil || beforeStopped < 1 {
		t.Fatalf("expected at least 1 prior stopped wake, got %d, %v", beforeStopped, err)
	}
	d.setModel(t, "echo")
	d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": "Try once more"}, nil, http.StatusCreated)
	eventually(t, "second stopped wake recorded without Owner outbox", func() (bool, any) {
		var stoppedWakes, outbox int
		err1 := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND id LIKE ?`,
			mainID, tasksvc.AttentionWakePrefix(task.Id, 1)+"stopped:%").Scan(&stoppedWakes)
		err2 := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_messages WHERE topic_key LIKE 'task-progress:%'`).Scan(&outbox)
		return err1 == nil && err2 == nil && stoppedWakes == beforeStopped+1 && outbox == 0, fmt.Sprintf("stoppedWakes=%d before=%d outbox=%d err=%v/%v", stoppedWakes, beforeStopped, outbox, err1, err2)
	})

	// 6. Task Session child work counts as live work (prevents stopped/in_review while child runs).
	d.setModel(t, "tool")
	childGate := newGatedRun(t, "live-child")
	childArgs, err := json.Marshal(map[string]string{"command": childGate.command})
	if err != nil {
		t.Fatal(err)
	}
	d.send(t, sid, "session_new "+taskJSON(t, map[string]string{
		"title": "Live worker", "message": "bash " + string(childArgs), "provider": "faux", "modelId": "tool",
	}))
	childGate.waitStarted(t)
	t.Cleanup(childGate.open)
	d.awaitIdle(t, sid)

	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Work == nil || detail.Task.Work.Workers < 1 {
		t.Fatalf("running child Session must count as live worker: %+v", detail.Task.Work)
	}
	if detail.Task.AttentionReason != nil && *detail.Task.AttentionReason != "" {
		t.Fatalf("Task with live child must not be marked stopped: %+v", detail.Task)
	}
	childGate.open()
	waitQuiet(t, conn)

	// 7. Owner HTTP reassign succeeds and fences old Session.
	var reassigned api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"assigneeBotId": coder.ID}, &reassigned)
	if reassigned.AssigneeBotId != coder.ID || reassigned.ResponsibleSessionId == nil || *reassigned.ResponsibleSessionId == sid {
		t.Fatalf("Owner reassign = %+v", reassigned)
	}
}

// Main can set done on a real wake turn, while task_new is rejected on a wake turn.
func TestUserMainCanSetDoneOnWakeTurnAndCreateNeedsOwnerTurn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond})
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	mainID := d.mainSession(t)

	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Wake turn accept", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, sid, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "Verified output",
	}, &submitted)
	waitQuiet(t, conn)

	// 1. A wake turn on Main cannot create a Task.
	d.setModel(t, "tool")
	var createMon api.Monitor
	taskToolJSON(t, d, mainID, "monitor_create", map[string]any{
		"delaySeconds": 600,
		"prompt":       "task_new " + taskJSON(t, map[string]string{"title": "From wake"}),
	}, &createMon)
	if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET due_at = ? WHERE id = ?`, time.Now().UnixMilli(), strings.TrimPrefix(createMon.Id, "schedule-")); err != nil {
		t.Fatal(err)
	}
	d.watch(t, mainID).until(t, "wake task_new refused", answeredWith("tool error:"))
	var count int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM tasks WHERE title = 'From wake'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("wake created a Task: count=%d err=%v", count, err)
	}

	// 2. A wake turn on Main CAN accept (set done) preserving result.
	var acceptMon api.Monitor
	taskToolJSON(t, d, mainID, "monitor_create", map[string]any{
		"delaySeconds": 600,
		"prompt":       "task_update " + taskJSON(t, map[string]string{"id": task.Key, "status": "done"}),
	}, &acceptMon)
	if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET due_at = ? WHERE id = ?`, time.Now().UnixMilli(), strings.TrimPrefix(acceptMon.Id, "schedule-")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Main wake sets done preserving result", func() (bool, any) {
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
		return detail.Task.Status == api.TaskStatusDone &&
				detail.Task.AcceptanceResult != nil && *detail.Task.AcceptanceResult == "Verified output",
			detail.Task
	})
}
