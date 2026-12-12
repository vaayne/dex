package app_test

import (
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// waitQuiet waits until no input is pending in any Session, so nothing can still pick up the Task.
func waitQuiet(t *testing.T, conn *sql.DB) {
	t.Helper()
	eventually(t, "no pending input in any Session", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE status = 'pending'`).Scan(&n)
		return err == nil && n == 0, fmt.Sprintf("pending=%d err=%v", n, err)
	})
}

func waitAdvisorResultSettled(t *testing.T, conn *sql.DB, main int64) string {
	t.Helper()
	advisor := waitExecution(t, conn, main, "Advisor", "done")
	waitResultSubmission(t, conn, advisor.ResultID, "done")
	return advisor.ResultID
}

// The faux tool model can start a child from a selected Task message. Keep the
// Advisor gated so the caller can select a text or scripted model for Main.
func startSelectedAdvisor(t *testing.T, d *dex, conn *sql.DB, main int64, taskID, dir string) execution {
	t.Helper()
	d.setModel(t, "tool")
	id := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", main), map[string]string{
		"id": id, "taskId": taskID,
		"text": "session_new " + childJSON(t, map[string]any{"title": "Advisor", "message": taskGate(t, dir, "advisor"), "provider": "faux", "modelId": "bash"}),
	}, nil, http.StatusAccepted)
	waitTaskFile(t, filepath.Join(dir, "advisor.pid"))
	waitResultSubmission(t, conn, id, "done")
	return waitExecution(t, conn, main, "Advisor", "running")
}

func createUnattendedFixtureTask(t *testing.T, d *dex) api.TaskSummary {
	t.Helper()
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Review plan", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	return task
}

func unattendedWakes(t *testing.T, conn *sql.DB, taskKey string) (count int, latest string) {
	t.Helper()
	err := conn.QueryRowContext(t.Context(), `SELECT count(*), coalesce(max(s.id), '') FROM submissions s, json_each(s.content, '$.items') item
WHERE s.kind = 'task_wake' AND item.value ->> 'reason' = 'unattended' AND item.value ->> 'taskKey' = ?`, taskKey).Scan(&count, &latest)
	if err != nil {
		t.Fatal(err)
	}
	return count, latest
}

func assertUnattendedWakes(t *testing.T, conn *sql.DB, taskKey string, want int) string {
	t.Helper()
	n, latest := unattendedWakes(t, conn, taskKey)
	if n != want {
		t.Fatalf("%s has %d unattended wakes, want %d", taskKey, n, want)
	}
	return latest
}

func assertUnattendedDone(t *testing.T, conn *sql.DB, taskKey string, want int) {
	t.Helper()
	wake := assertUnattendedWakes(t, conn, taskKey, want)
	waitResultSubmission(t, conn, wake, "done")
	waitQuiet(t, conn)
	assertUnattendedWakes(t, conn, taskKey, want)
	t.Logf("%s: %d unattended wake(s), latest %s settled done", taskKey, want, wake)
}

func TestUserChatCreatedTaskIsPickedUpAfterAdvisorResult(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	dir := t.TempDir()

	// Given an ordinary chat where Main creates a Task and starts a gated Advisor in the same turn.
	d.setModel(t, "spawn")
	code := `await tools.task_new({title: "Review plan", status: "in_progress"});
return await tools.session_new(` + childJSON(t, map[string]any{
		"title": "Advisor", "message": taskGate(t, dir, "advisor"), "provider": "faux", "modelId": "bash",
	}) + `);`
	path := fmt.Sprintf("/api/bots/default/sessions/%d/messages", main)
	message := map[string]string{"id": uuid.NewV7().String(), "text": childJSON(t, map[string]any{"tool": "codemode", "code": code})}
	d.must(t, http.MethodPost, path, message, nil, http.StatusAccepted)
	waitTaskFile(t, filepath.Join(dir, "advisor.pid"))
	waitResultSubmission(t, conn, message["id"], "done")
	d.setModel(t, "echo")

	// When the Advisor answers and Main settles the result with a progress-only reply.
	releaseResultGate(t, dir, "advisor")
	result := waitAdvisorResultSettled(t, conn, main)
	var taskID, taskKey string
	if err := conn.QueryRowContext(t.Context(), `SELECT id, 'T-' || number FROM tasks WHERE title = 'Review plan' AND status = 'in_progress'`).Scan(&taskID, &taskKey); err != nil {
		t.Fatal(err)
	}

	// Then one nudge finishes without any Task Session link. A verbatim retry changes nothing.
	t.Logf("Advisor result %s settled done", result)
	assertUnattendedDone(t, conn, taskKey, 1)
	var links, inputsBefore, inputsAfter int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM task_sessions WHERE task_id = ?`, taskID).Scan(&links); err != nil || links != 0 {
		t.Fatalf("chat-created Task has %d Session links, err=%v", links, err)
	}
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions`).Scan(&inputsBefore); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPost, path, message, nil, http.StatusAccepted)
	waitQuiet(t, conn)
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions`).Scan(&inputsAfter); err != nil || inputsAfter != inputsBefore {
		t.Fatalf("retry changed input count from %d to %d, err=%v", inputsBefore, inputsAfter, err)
	}
	assertUnattendedWakes(t, conn, taskKey, 1)
}

func TestUserSelectedTaskIsPickedUpAfterAdvisorResult(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	task := createUnattendedFixtureTask(t, d)
	dir := t.TempDir()

	// Given an Owner message on the Task that starts a gated Advisor.
	// When the Advisor answers and Main settles the result with a progress-only reply.
	startSelectedAdvisor(t, d, conn, main, task.Id, dir)
	d.setModel(t, "echo")
	releaseResultGate(t, dir, "advisor")
	result := waitAdvisorResultSettled(t, conn, main)

	// Then one nudge finishes, without changing the existing Task Session link.
	t.Logf("Advisor result %s settled done", result)
	assertUnattendedDone(t, conn, task.Key, 1)
	var links int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM task_sessions WHERE task_id = ?`, task.Id).Scan(&links); err != nil || links != 1 {
		t.Fatalf("selected Task has %d Session links, err=%v", links, err)
	}
}

// TestUserMainStopKeepsQueuedTaskWake checks the Stop boundary: Main foreground Stop does not
// withdraw a Task wake that waits behind the stopped turn.
func TestUserMainStopKeepsQueuedTaskWake(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	dir := t.TempDir()

	// Given Main busy on a held turn, and a Task handed to this Bot while Main is busy.
	d.setModel(t, "bash")
	d.send(t, main, taskGate(t, dir, "stop-hold"))
	waitTaskFile(t, filepath.Join(dir, "stop-hold.pid"))
	coder := d.createCoder(t)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Handoff", "assigneeBotId": coder.ID, "status": "in_progress"}, &task, http.StatusCreated)
	d.must(t, http.MethodPatch, "/api/tasks/"+task.Key, map[string]string{"assigneeBotId": "default"}, nil)
	var wakeID string
	eventually(t, "queued Task wake in Main", func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE session_id = ? AND kind = 'task_wake' AND status = 'pending'`, main).Scan(&wakeID)
		return err == nil, err
	})

	// When the Owner stops the foreground turn.
	d.setModel(t, "echo")
	target := d.watch(t, main).activeRunTarget(t)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort?runTarget=%s", main, url.QueryEscape(target)), nil, nil)
	waitTaskPIDGone(t, filepath.Join(dir, "stop-hold.pid"))

	// Then the queued Task wake still runs after Stop.
	got := waitResultSubmission(t, conn, wakeID, "done")
	t.Logf("evidence: wake=%s after Stop -> %+v", wakeID, got)
}

// TestUserRestartDoesNotReplayToolOrRecoverStalledTask checks the restart boundary. A held tool
// call marks a file once per run. After a graceful restart, the test counts the runs, and checks
// that a stalled Task stays without a holder.
func TestUserRestartDoesNotReplayToolOrRecoverStalledTask(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDex(t, dataDir, "")
	conn := sessionDB(t, d)
	main := d.mainSession(t)
	dir := t.TempDir()

	// Given a stalled in-progress Task (the control path above).
	task := createUnattendedFixtureTask(t, d)
	startSelectedAdvisor(t, d, conn, main, task.Id, dir)
	d.setModel(t, "echo")
	releaseResultGate(t, dir, "advisor")
	waitAdvisorResultSettled(t, conn, main)
	waitQuiet(t, conn)
	assertUnattendedDone(t, conn, task.Key, 1)

	// And a Main turn that runs a side-effecting command and holds, with one input queued behind it.
	marks := filepath.Join(dir, "marks")
	d.setModel(t, "bash")
	held := d.send(t, main, "echo run >> '"+marks+"'; "+taskGate(t, dir, "restart-hold"))
	waitTaskFile(t, filepath.Join(dir, "restart-hold.pid"))
	queued := d.send(t, main, "echo queued-after-restart")

	// When Dex shuts down and starts again on the same data directory, and the gate opens.
	d.stop()
	d = startDex(t, dataDir, "")
	d.setModel(t, "echo")
	if err := os.WriteFile(filepath.Join(dir, "restart-hold.gate"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	conn = sessionDB(t, d)
	heldState := waitSettled(t, conn, held)
	queuedState := waitSettled(t, conn, queued)
	waitQuiet(t, conn)
	assertUnattendedWakes(t, conn, task.Key, 1)
	data, _ := os.ReadFile(marks)
	runs := strings.Count(string(data), "run")
	t.Logf("evidence: held=%+v queued=%+v commandRuns=%d", heldState, queuedState, runs)

	// Then the side-effecting command ran once, and the stalled Task got no holder from restart.
	if runs != 1 {
		t.Errorf("command ran %d times across restart", runs)
	}
}

// waitSettled waits until an input is no longer pending and returns its status and reason.
func waitSettled(t *testing.T, conn *sql.DB, id string) string {
	t.Helper()
	var state string
	eventually(t, "input "+id+" settles", func() (bool, any) {
		var status, reason, answer string
		err := conn.QueryRowContext(t.Context(), `SELECT status, coalesce(reason, ''), substr(coalesce(answer, ''), 1, 80) FROM submissions WHERE id = ?`, id).Scan(&status, &reason, &answer)
		state = status + "/" + reason + "/" + answer
		return err == nil && status != "pending", fmt.Sprintf("state=%s err=%v", state, err)
	})
	return state
}

// The model boundary lets the test inspect or hold each real Main turn before
// replying with progress text or a codemode tool call. Children still use faux/bash.
type handoffModelRequest struct {
	userPrompt string
	reply      chan string // empty: progress text; non-empty: codemode source
}

func handoffModel(t *testing.T, d *dex, main int64) <-chan handoffModelRequest {
	t.Helper()
	requests := make(chan handoffModelRequest)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string         `json:"role"`
				Content jsontext.Value `json:"content"`
			} `json:"messages"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req := handoffModelRequest{reply: make(chan string, 1)}
		for _, m := range body.Messages {
			if m.Role == "user" {
				// OpenAI accepts a string or a list of text parts. In both cases the
				// raw value contains the marker for the most recent user prompt.
				req.userPrompt = string(m.Content)
			}
		}
		select {
		case requests <- req:
		case <-r.Context().Done():
			return
		case <-t.Context().Done():
			return
		}
		var code string
		select {
		case code = <-req.reply:
		case <-r.Context().Done():
			return
		case <-t.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if code == "" {
			_, _ = fmt.Fprint(w, "data: "+`{"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":"Progress noted"},"finish_reason":"stop"}]}`+"\n\n")
		} else {
			args, err := json.Marshal(map[string]string{"code": code})
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = fmt.Fprintf(w, "data: "+`{"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_handoff","type":"function","function":{"name":"codemode","arguments":%q}}]},"finish_reason":null}]}`+"\n\n", string(args))
			_, _ = fmt.Fprint(w, "data: "+`{"id":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	d.must(t, http.MethodPut, "/api/settings/providers/handoff-fixture", map[string]any{
		"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "models": []string{"handoff"},
	}, nil)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/settings", main), map[string]string{"provider": "handoff-fixture", "modelId": "handoff", "thinkingLevel": "off"}, nil)
	return requests
}

func nextHandoffRequest(t *testing.T, requests <-chan handoffModelRequest, text string) chan<- string {
	t.Helper()
	select {
	case req := <-requests:
		if !strings.Contains(req.userPrompt, text) {
			t.Fatalf("model input = %q, want %q", req.userPrompt, text)
		}
		return req.reply
	case <-time.After(15 * time.Second):
		t.Fatalf("no model request for %q", text)
		return nil
	}
}

func TestUserUnattendedWakeCanContinueOldWorker(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main, dir := d.mainSession(t), t.TempDir()

	// Given a selected Task whose Advisor finished its first turn.
	task := createUnattendedFixtureTask(t, d)
	advisor := startSelectedAdvisor(t, d, conn, main, task.Id, dir)
	requests := handoffModel(t, d, main)
	releaseResultGate(t, dir, "advisor")
	nextHandoffRequest(t, requests, "session-result") <- ""
	waitResultSubmission(t, conn, advisor.ResultID, "done")

	// When the first nudge sends more work to the same child, it remains the holder.
	wake := assertUnattendedWakes(t, conn, task.Key, 1)
	nextHandoffRequest(t, requests, "Task wake:") <- "return await tools.session_send(" + childJSON(t, map[string]string{
		"id": advisor.ID, "message": taskGate(t, dir, "continued"),
	}) + ");"
	nextHandoffRequest(t, requests, "Task wake:") <- ""
	waitTaskFile(t, filepath.Join(dir, "continued.pid"))
	continued := waitExecution(t, conn, main, "Advisor", "running")
	if continued.ID != advisor.ID || continued.Turn == advisor.Turn {
		t.Fatalf("did not continue the same child: first=%+v later=%+v", advisor, continued)
	}
	waitResultSubmission(t, conn, wake, "done")
	assertUnattendedWakes(t, conn, task.Key, 1)

	// Then the new child result re-arms a second nudge, but a text-only nudge does not re-arm again.
	releaseResultGate(t, dir, "continued")
	nextHandoffRequest(t, requests, "session-result") <- ""
	waitResultSubmission(t, conn, continued.ResultID, "done")
	nextHandoffRequest(t, requests, "Task wake:") <- ""
	assertUnattendedDone(t, conn, task.Key, 2)
	assertUnattendedMarkers(t, conn, task.Id, advisor.ResultID, continued.ResultID)
}

func TestUserStopOnUnattendedWakeDoesNotNudgeAgain(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main, dir := d.mainSession(t), t.TempDir()

	// Given Main running a nudge, and a new Owner note that would otherwise re-arm it.
	task := createUnattendedFixtureTask(t, d)
	advisor := startSelectedAdvisor(t, d, conn, main, task.Id, dir)
	requests := handoffModel(t, d, main)
	releaseResultGate(t, dir, "advisor")
	nextHandoffRequest(t, requests, "session-result") <- ""
	waitResultSubmission(t, conn, advisor.ResultID, "done")
	wake := assertUnattendedWakes(t, conn, task.Key, 1)
	_ = nextHandoffRequest(t, requests, "Task wake:") // Do not answer before the Owner stops this run.
	d.must(t, http.MethodPost, "/api/tasks/"+task.Key+"/entries", map[string]string{"content": "Owner supplied more context"}, nil, http.StatusCreated)

	// When the Owner stops the foreground nudge.
	target := d.watch(t, main).activeRunTarget(t)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort?runTarget=%s", main, url.QueryEscape(target)), nil, nil)

	// Then the nudge is stopped, not replaced after the session goes quiet.
	if row := waitResultSubmission(t, conn, wake, "unanswered"); row.reason != "stopped" && row.reason != "aborted" {
		t.Fatalf("stopped wake = %+v", row)
	}
	waitQuiet(t, conn)
	assertUnattendedWakes(t, conn, task.Key, 1)
	assertUnattendedMarkers(t, conn, task.Id, advisor.ResultID)
}

func TestUserGetsOneMergedUnattendedWakeForTwoTasks(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main, dir := d.mainSession(t), t.TempDir()

	// Given two Tasks with separate Advisor turns and a busy assignee Main.
	d.setModel(t, "spawn")
	var parents []int64
	for _, name := range []string{"first", "second"} {
		parent := d.newSession(t).ID
		parents = append(parents, parent)
		code := `await tools.task_new({title: ` + childJSON(t, name) + `, status: "in_progress"});
return await tools.session_new(` + childJSON(t, map[string]string{
			"title": "Advisor", "message": taskGate(t, dir, name), "provider": "faux", "modelId": "bash",
		}) + `);`
		initial := d.send(t, parent, childJSON(t, map[string]string{"tool": "codemode", "code": code}))
		waitTaskFile(t, filepath.Join(dir, name+".pid"))
		waitResultSubmission(t, conn, initial, "done")
	}
	requests := handoffModel(t, d, main)
	busy := d.send(t, main, "Keep Main busy until both results settle")
	finishMain := nextHandoffRequest(t, requests, "Keep Main busy")

	// When both results settle without picking up their Tasks, the second nudge
	// joins the one already waiting behind the busy Main turn.
	releaseResultGate(t, dir, "first")
	first := waitAdvisorResultSettled(t, conn, parents[0])
	wake := assertUnattendedWakes(t, conn, "T-1", 1)
	waitResultSubmission(t, conn, wake, "pending")
	assertUnattendedWakes(t, conn, "T-2", 0)
	releaseResultGate(t, dir, "second")
	second := waitAdvisorResultSettled(t, conn, parents[1])
	if other := assertUnattendedWakes(t, conn, "T-2", 1); other != wake {
		t.Fatalf("wakes were split: %s and %s", wake, other)
	}

	// Then exactly one wake runs after Main is free, with one marker per Task.
	finishMain <- ""
	waitResultSubmission(t, conn, busy, "done")
	nextHandoffRequest(t, requests, "Task wake:") <- ""
	assertUnattendedDone(t, conn, "T-1", 1)
	assertUnattendedDone(t, conn, "T-2", 1)
	for i, result := range []string{first, second} {
		var id string
		if err := conn.QueryRowContext(t.Context(), `SELECT id FROM tasks WHERE number = ?`, i+1).Scan(&id); err != nil {
			t.Fatal(err)
		}
		assertUnattendedMarkers(t, conn, id, result)
	}
}

func TestUserDerivedHolderFromResultDoesNotGrantTaskLink(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	main, dir := d.mainSession(t), t.TempDir()

	// Given an Advisor for a selected Task, and Main receives its result.
	task := createUnattendedFixtureTask(t, d)
	advisor := startSelectedAdvisor(t, d, conn, main, task.Id, dir)
	requests := handoffModel(t, d, main)
	releaseResultGate(t, dir, "advisor")

	// When Main starts a gated worker from that result, and Main settles with text.
	nextHandoffRequest(t, requests, "session-result") <- "return await tools.session_new(" + childJSON(t, map[string]string{
		"title": "Worker", "message": taskGate(t, dir, "worker"), "provider": "faux", "modelId": "bash",
	}) + ");"
	nextHandoffRequest(t, requests, "session-result") <- ""
	waitTaskFile(t, filepath.Join(dir, "worker.pid"))
	worker := waitExecution(t, conn, main, "Worker", "running")
	waitResultSubmission(t, conn, advisor.ResultID, "done")

	// Then the unlinked worker is a holder without gaining a Task link or causing a nudge.
	var links int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM task_sessions WHERE session_id = ?`, worker.ID).Scan(&links); err != nil || links != 0 {
		t.Fatalf("derived worker has %d Task Session links, err=%v", links, err)
	}
	assertUnattendedWakes(t, conn, task.Key, 0)
	releaseResultGate(t, dir, "worker")
	nextHandoffRequest(t, requests, "session-result") <- ""
	waitResultSubmission(t, conn, worker.ResultID, "done")
	nextHandoffRequest(t, requests, "Task wake:") <- ""
	assertUnattendedDone(t, conn, task.Key, 1)
	assertUnattendedMarkers(t, conn, task.Id, worker.ResultID)
}

func assertUnattendedMarkers(t *testing.T, conn *sql.DB, taskID string, inputs ...string) {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), `SELECT meta_json ->> 'inputId' FROM task_entries
WHERE task_id = ? AND actor_kind = 'system' AND kind = 'note' AND tag = 'handoff' AND meta_json ->> 'unattended' = 1 ORDER BY seq`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil || !slices.Equal(got, inputs) {
		t.Fatalf("unattended markers = %q, want %q, err=%v", got, inputs, err)
	}
}

// queuedUnattendedFixture has a genuine nudge waiting in control storage while
// the assignee's Main is answering unrelated chat.
type queuedUnattendedFixture struct {
	task       api.TaskSummary
	main       int64
	wake, busy string
	finishMain chan<- string
	requests   <-chan handoffModelRequest
}

func queueUnattendedBehindBusyMain(t *testing.T, d *dex, conn *sql.DB, dir string) queuedUnattendedFixture {
	t.Helper()
	d.setModel(t, "spawn")
	parent, main := d.newSession(t).ID, d.mainSession(t)
	code := `await tools.task_new({title: "Queued handoff", status: "in_progress"});
return await tools.session_new(` + childJSON(t, map[string]string{
		"title": "Advisor", "message": taskGate(t, dir, "advisor"), "provider": "faux", "modelId": "bash",
	}) + `);`
	input := d.send(t, parent, childJSON(t, map[string]string{"tool": "codemode", "code": code}))
	waitTaskFile(t, filepath.Join(dir, "advisor.pid"))
	waitResultSubmission(t, conn, input, "done")
	requests := handoffModel(t, d, main)
	busy := d.send(t, main, "Busy before handoff")
	finishMain := nextHandoffRequest(t, requests, "Busy before handoff")
	releaseResultGate(t, dir, "advisor")
	waitAdvisorResultSettled(t, conn, parent)
	var detail struct {
		Task api.TaskSummary `json:"task"`
	}
	d.must(t, http.MethodGet, "/api/tasks/T-1", nil, &detail)
	wake := assertUnattendedWakes(t, conn, detail.Task.Key, 1)
	waitResultSubmission(t, conn, wake, "pending")
	return queuedUnattendedFixture{detail.Task, main, wake, busy, finishMain, requests}
}

func TestUserDoesNotReceiveStaleUnattendedWake(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"backlog", "reassigned", "worker took over", "merged assignment survives"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			conn, dir := sessionDB(t, d), t.TempDir()

			// Given a Task nudge waiting behind a busy Main.
			f := queueUnattendedBehindBusyMain(t, d, conn, dir)

			// When the Owner changes the Task or gets a new worker before the nudge can run.
			var workerInput string
			var retained api.TaskSummary
			switch change {
			case "backlog":
				d.must(t, http.MethodPatch, "/api/tasks/"+f.task.Key, map[string]string{"status": "backlog"}, nil)
			case "reassigned":
				coder := d.createCoder(t)
				d.must(t, http.MethodPatch, "/api/tasks/"+f.task.Key, map[string]string{"assigneeBotId": coder.ID}, nil)
			case "merged assignment survives":
				coder := d.createCoder(t)
				d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Another assignment", "assigneeBotId": coder.ID}, &retained, http.StatusCreated)
				d.must(t, http.MethodPatch, "/api/tasks/"+retained.Key, map[string]string{"assigneeBotId": "default"}, nil)
				d.must(t, http.MethodPatch, "/api/tasks/"+f.task.Key, map[string]string{"status": "backlog"}, nil)
			case "worker took over":
				workerInput = uuid.NewV7().String()
				d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", f.main), map[string]string{
					"id": workerInput, "taskId": f.task.Id, "text": "Start a replacement worker",
				}, nil, http.StatusAccepted)
			}
			f.finishMain <- ""
			waitResultSubmission(t, conn, f.busy, "done")
			if workerInput != "" {
				nextHandoffRequest(t, f.requests, "Start a replacement worker") <- "return await tools.session_new(" + childJSON(t, map[string]string{
					"title": "Worker", "message": taskGate(t, dir, "worker"), "provider": "faux", "modelId": "bash",
				}) + ");"
				nextHandoffRequest(t, f.requests, "Start a replacement worker") <- ""
				waitTaskFile(t, filepath.Join(dir, "worker.pid"))
				waitResultSubmission(t, conn, workerInput, "done")
			}

			if retained.Id != "" {
				// The same wake runs with its original assignment item, not the stale item.
				nextHandoffRequest(t, f.requests, "Task wake:") <- ""
				row := waitResultSubmission(t, conn, f.wake, "done")
				var payload tasksvc.WakePayload
				if err := json.Unmarshal([]byte(row.content), &payload); err != nil || !slices.Equal(payload.Items, []tasksvc.WakeItem{{TaskKey: retained.Key, Reason: tasksvc.WakeAssigned}}) {
					t.Fatalf("merged wake = %s, err=%v", row.content, err)
				}
				waitQuiet(t, conn)
				return
			}

			// Then the stale wake is withdrawn without being sent to the model.
			var status, reason string
			var admitted sql.NullInt64
			eventually(t, "wake withdrawn or admitted", func() (bool, any) {
				err := conn.QueryRowContext(t.Context(), `SELECT status, coalesce(reason, ''), admitted_at FROM submissions WHERE id = ?`, f.wake).Scan(&status, &reason, &admitted)
				return err == nil && (status != "pending" || admitted.Valid), fmt.Sprintf("status=%s reason=%s admitted=%v err=%v", status, reason, admitted, err)
			})
			if status != "unanswered" || reason != "withdrawn" || admitted.Valid {
				t.Fatalf("stale wake: status=%s reason=%s admitted=%v", status, reason, admitted)
			}
		})
	}
}

func TestUserSeesTaskHandoffChangeFromQueuedToActiveToUnattended(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)

	// Given a queued handoff and an unrelated ready Task.
	f := queueUnattendedBehindBusyMain(t, d, conn, t.TempDir())
	var ready api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Not started", "assigneeBotId": "default"}, &ready, http.StatusCreated)
	assertHandoff := func(want string) {
		t.Helper()
		var list struct {
			Tasks []api.TaskSummary `json:"tasks"`
		}
		var detail struct {
			Task api.TaskSummary `json:"task"`
		}
		d.must(t, http.MethodGet, "/api/tasks", nil, &list)
		d.must(t, http.MethodGet, "/api/tasks/"+f.task.Key, nil, &detail)
		got := make(map[string]string)
		for _, task := range list.Tasks {
			if task.Handoff != nil {
				got[task.Key] = string(*task.Handoff)
			}
		}
		if got[f.task.Key] != want || detail.Task.Handoff == nil || string(*detail.Task.Handoff) != want || got[ready.Key] != "" {
			t.Fatalf("handoff list=%v detail=%v; want %s=%q and none for %s", got, detail.Task.Handoff, f.task.Key, want, ready.Key)
		}
	}
	assertHandoff("queued")

	// When Main can admit the wake, then it is active until the turn ends.
	f.finishMain <- ""
	finishWake := nextHandoffRequest(t, f.requests, "Task wake:")
	eventually(t, "handoff wake admitted", func() (bool, any) {
		var admitted sql.NullInt64
		err := conn.QueryRowContext(t.Context(), `SELECT admitted_at FROM submissions WHERE id = ?`, f.wake).Scan(&admitted)
		return err == nil && admitted.Valid, err
	})
	assertHandoff("active")
	finishWake <- ""
	assertUnattendedDone(t, conn, f.task.Key, 1)
	assertHandoff("unattended")
}

func TestUserNewAssigneeGetsHandoffWhileOldWakeStillWaits(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)

	// Given an unattended wake queued behind the original assignee's busy Main.
	f := queueUnattendedBehindBusyMain(t, d, conn, t.TempDir())
	coder := d.createCoder(t)
	var newMain api.Session
	d.must(t, http.MethodGet, "/api/bots/"+coder.ID+"/sessions/main", nil, &newMain)

	// When the Owner reassigns it and the new assignee replies with text only.
	d.must(t, http.MethodPatch, "/api/tasks/"+f.task.Key, map[string]string{"assigneeBotId": coder.ID}, nil)
	var assigned string
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE session_id = ? AND kind = 'task_wake' AND content LIKE '%"assigned"%'`, newMain.Id).Scan(&assigned); err != nil {
		t.Fatal(err)
	}
	waitResultSubmission(t, conn, assigned, "done")

	// Then the stale queued wake does not stop the new assignee receiving a handoff.
	var n int
	var wake string
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*), coalesce(max(id), '') FROM submissions
WHERE session_id = ? AND kind = 'task_wake' AND content LIKE '%"unattended"%'`, newMain.Id).Scan(&n, &wake); err != nil || n != 1 {
		t.Fatalf("new assignee has %d unattended wakes, want 1 while the old wake is pending (err=%v)", n, err)
	}
	waitResultSubmission(t, conn, wake, "done")
	waitResultSubmission(t, conn, f.wake, "pending")
	f.finishMain <- ""
	waitResultSubmission(t, conn, f.wake, "unanswered")
	waitQuiet(t, conn)
	assertUnattendedWakes(t, conn, f.task.Key, 1)
}

func TestUserGetsHandoffAfterQuietFinalMonitorCheck(t *testing.T) {
	t.Parallel()
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), AutomationCheck: 100 * time.Millisecond})
	conn := sessionDB(t, d)
	main := d.mainSession(t)

	// Given an in-progress Task whose Owner turn leaves only a two-check Monitor.
	task := createUnattendedFixtureTask(t, d)
	d.setModel(t, "tool")
	id := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", main), map[string]string{
		"id": id, "taskId": task.Id,
		"text": `monitor_create {"type":"check", "delaySeconds":60,"intervalSeconds":60,"maxRuns":2,"prompt":"Check CI status","command":"printf unchanged"}`,
	}, nil, http.StatusAccepted)
	waitResultSubmission(t, conn, id, "done")
	d.setModel(t, "echo")
	var monitor string
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM monitors WHERE source_submission_id = ?`, id).Scan(&monitor); err != nil {
		t.Fatal(err)
	}
	waitCheck := func(wantState, wantOutcome string) {
		t.Helper()
		// Advance the stored deadline; the real scheduler and Runner still do the check.
		if _, err := conn.ExecContext(t.Context(), `UPDATE monitors SET due_at = ? WHERE id = ?`, time.Now().UnixMilli(), monitor); err != nil {
			t.Fatal(err)
		}
		eventually(t, "monitor "+wantOutcome, func() (bool, any) {
			var state, outcome string
			err := conn.QueryRowContext(t.Context(), `SELECT state, outcome FROM monitors WHERE id = ?`, monitor).Scan(&state, &outcome)
			return err == nil && state == wantState && outcome == wantOutcome, fmt.Sprintf("state=%s outcome=%s err=%v", state, outcome, err)
		})
	}
	waitCheck("scheduled", "baseline recorded")
	assertUnattendedWakes(t, conn, task.Key, 0)

	// When the final check still has no change, then one nudge runs without a Monitor output input.
	waitCheck("fired", "no change")
	assertUnattendedDone(t, conn, task.Key, 1)
	var outputs int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE id LIKE ?`, "monitor:"+monitor+":%").Scan(&outputs); err != nil || outputs != 0 {
		t.Fatalf("quiet monitor queued %d output inputs (err=%v)", outputs, err)
	}
}
