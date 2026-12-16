package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/event"
)

func TestUserUsesTheSameEventMonitorThroughAPIAndACP(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"API", "ACP"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			d := startDex(t, dir, "")
			d.setModel(t, "echo")
			db := controlWriteDB(t, dir)
			intake := event.New(db, nil)
			when := time.Now().Add(-time.Minute).UnixMilli()
			accept := func(key, kind, head string, at int64, trusted, create bool) event.Receipt {
				t.Helper()
				r, err := intake.Accept(t.Context(), event.Event{Namespace: "ci/local", Type: kind, ReceiptKey: key, ChangeKey: key,
					Objects: []event.Object{{Type: "pull", Key: "8"}}, Revision: head, OccurredAt: at, Content: key,
					CreateTask: create, ResolveWait: trusted, TaskBotID: "default", Title: "CI monitor"})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			seed := accept("initial", "pull.opened", "h1", when, false, true)
			accept("prior-success", "check.success", "h1", when+1, true, false)
			accept("old-success", "lint.success", "old-head", when+2, true, false)
			accept("fake-success", "lint.success", "h1", when+3, false, false)
			if seed.TaskID == "" {
				t.Fatal("expected a linked Task")
			}
			var target api.TaskSummary
			d.must(t, http.MethodPatch, "/api/tasks/"+seed.TaskID, map[string]string{"status": "in_progress"}, &target)
			waitQuiet(t, sessionDB(t, d))
			id := *target.ResponsibleSessionId
			call := func(name string, args map[string]any) string {
				return strings.TrimPrefix(taskTool(t, d, id, name, args), "tool: ")
			}
			if mode == "ACP" {
				registerAcpProvider(t, d)
				project := t.TempDir()
				release := holdAcpMCP(t, project)
				d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": project}, nil)
				d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
				d.send(t, id, "Observe CI")
				client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
				t.Cleanup(func() { _, _ = release.WriteString("release\n") })
				call = func(name string, args map[string]any) string {
					return acpMCPText(t, callAcpTool(t, client, name, args))
				}
			}
			deadline := time.Now().Add(time.Hour).UnixMilli()
			args := map[string]any{"namespace": "ci/local", "objectType": "pull", "objectKey": "8", "eventType": "check.success", "revision": "h1", "deadlineAt": deadline}
			create := func() api.Monitor {
				t.Helper()
				var got api.Monitor
				out := call("monitor_create", args)
				if err := json.Unmarshal([]byte(out), &got); err != nil || string(got.State) != "scheduled" || !strings.HasPrefix(got.Id, "schedule-") {
					t.Fatalf("want scheduled schedule-* monitor, got %s: %v", out, err)
				}
				return got
			}
			args["command"] = "false"
			if got := call("monitor_create", args); !strings.Contains(got, "accepts only") && !strings.Contains(got, "Nothing ran") {
				t.Fatalf("event accepted a command: %s", got)
			}
			delete(args, "command")

			// A wait no longer requires a prior task_objects link.
			args["objectKey"] = "unlinked"
			unlinked := create()
			if got := call("monitor_stop", map[string]any{"id": unlinked.Id}); !strings.Contains(got, "cancelled") {
				t.Fatalf("stop unlinked: %s", got)
			}

			// A condition that already has a trusted event fires automatically via the monitor dispatcher.
			args["objectKey"] = "8"
			alreadyObserved := create()
			eventually(t, "prior trusted event fires monitor", func() (bool, any) {
				var state string
				var endedAt int64
				err := db.QueryRowContext(t.Context(), `SELECT state, coalesce(ended_at, 0) FROM monitors WHERE id = ?`, strings.TrimPrefix(alreadyObserved.Id, "schedule-")).Scan(&state, &endedAt)
				return err == nil && state == "fired" && endedAt > when, fmt.Sprintf("state=%q endedAt=%d err=%v", state, endedAt, err)
			})

			// A pending wait shows up in monitor_list and as a wait blocker on the Task until stopped.
			args["eventType"] = "lint.success"
			pending := create()
			if got := call("monitor_list", nil); !strings.Contains(got, alreadyObserved.Id) || !strings.Contains(got, pending.Id) {
				t.Fatalf("list: %s", got)
			}
			var detail api.TaskDetail
			d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
			if len(detail.Blockers) != 1 || string(detail.Blockers[0].Kind) != "wait" || detail.Blockers[0].MonitorId == nil || *detail.Blockers[0].MonitorId != pending.Id {
				t.Fatalf("want wait blocker %s, got %+v", pending.Id, detail.Blockers)
			}
			if got := call("monitor_stop", map[string]any{"id": pending.Id}); !strings.Contains(got, "cancelled") {
				t.Fatalf("stop: %s", got)
			}
			accept("late-after-stop", "lint.success", "h1", when+4, true, false)
			var state string
			if err := db.QueryRowContext(t.Context(), `SELECT state FROM monitors WHERE id = ?`, strings.TrimPrefix(pending.Id, "schedule-")).Scan(&state); err != nil || state != "cancelled" {
				t.Fatalf("cancelled monitor changed after late event: state=%q err=%v", state, err)
			}
			d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
			if len(detail.Blockers) != 0 {
				t.Fatalf("stopped monitor should clear wait blocker: %+v", detail.Blockers)
			}
		})
	}
}

func TestUserMonitorsSourceWithoutTask(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	db := controlWriteDB(t, dir)
	intake := event.New(db, nil)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	var m api.Monitor
	taskToolJSON(t, d, main.ID, "monitor_create", map[string]any{"namespace": "ci/local", "objectType": "pull", "objectKey": "8", "eventType": "check.success", "revision": "h1", "deadlineAt": deadline}, &m)
	id := strings.TrimPrefix(m.Id, "schedule-")
	observe := func(key, bot, head string, trusted bool) {
		t.Helper()
		receipt, err := intake.Accept(t.Context(), event.Event{Namespace: "ci/local", Type: "check.success", ReceiptKey: key, ChangeKey: key, Objects: []event.Object{{Type: "pull", Key: "8"}}, Revision: head, OccurredAt: time.Now().UnixMilli(), Content: key, ResolveWait: trusted, TaskBotID: bot})
		if err != nil || receipt.TaskID != "" {
			t.Fatalf("unexpected routing: %+v, %v", receipt, err)
		}
	}
	observe("untrusted", "default", "h1", false)
	observe("other", "other", "h1", true)
	observe("stale", "default", "h0", true)
	var due int64
	if err := db.QueryRowContext(t.Context(), `SELECT due_at FROM monitors WHERE id=?`, id).Scan(&due); err != nil || due != deadline {
		t.Fatalf("unmatched event moved deadline: %d, %v", due, err)
	}
	d.setModel(t, "echo")
	observe("match", "default", "h1", true)
	eventually(t, "one event wake in the original Session", func() (bool, any) {
		var n int
		err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM monitors m JOIN submissions s ON s.id=m.fire_submission_id WHERE m.id=? AND m.state='fired' AND s.session_id=? AND s.source = 'wake'`, id, main.ID).Scan(&n)
		return err == nil && n == 1, fmt.Sprint(n, err)
	})
}

func TestUserTaskWaitClearsWhenEventArrives(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	db := controlWriteDB(t, dir)
	intake := event.New(db, nil)

	// Given an in_progress Task whose delivery Session registers an event Monitor (no prior task_objects link needed).
	var target api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Wait for CI", "assigneeBotId": "default", "status": "in_progress",
	}, &target, http.StatusCreated)
	waitQuiet(t, sessionDB(t, d))
	sid := *target.ResponsibleSessionId
	deadline := time.Now().Add(time.Hour).UnixMilli()
	var m api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{
		"namespace": "ci/local", "objectType": "pull", "objectKey": "42",
		"eventType": "check.success", "revision": "sha-1", "deadlineAt": deadline,
	}, &m)
	monID := strings.TrimPrefix(m.Id, "schedule-")

	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
	if !detail.Task.Blocked || len(detail.Blockers) != 1 || string(detail.Blockers[0].Kind) != "wait" ||
		detail.Blockers[0].MonitorId == nil || *detail.Blockers[0].MonitorId != m.Id ||
		detail.Blockers[0].Namespace == nil || *detail.Blockers[0].Namespace != "ci/local" ||
		detail.Blockers[0].ObjectType == nil || *detail.Blockers[0].ObjectType != "pull" ||
		detail.Blockers[0].ObjectKey == nil || *detail.Blockers[0].ObjectKey != "42" ||
		detail.Blockers[0].EventType == nil || *detail.Blockers[0].EventType != "check.success" {
		t.Fatalf("unexpected wait blocker: %+v", detail.Blockers)
	}

	// When a matching trusted event arrives for the Bot.
	d.setModel(t, "echo")
	if _, err := intake.Accept(t.Context(), event.Event{
		Namespace: "ci/local", Type: "check.success", ReceiptKey: "ci-pass", ChangeKey: "ci-pass",
		Objects: []event.Object{{Type: "pull", Key: "42"}}, Revision: "sha-1",
		OccurredAt: time.Now().UnixMilli(), Content: "CI passed", ResolveWait: true, TaskBotID: "default",
	}); err != nil {
		t.Fatal(err)
	}

	// Then the Monitor fires, the wait blocker clears, and the Task Session wakes with monitor_ended.
	eventually(t, "event monitor fires and wakes Task Session", func() (bool, any) {
		var state string
		var wakes int
		err1 := db.QueryRowContext(t.Context(), `SELECT state FROM monitors WHERE id = ?`, monID).Scan(&state)
		err2 := db.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'task' AND instr(content, '"reason":"monitor_ended"') > 0 AND instr(content, ?) > 0`, sid, monID).Scan(&wakes)
		var cur api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &cur)
		return err1 == nil && err2 == nil && state == "fired" && wakes == 1 && len(cur.Blockers) == 0,
			fmt.Sprintf("state=%q wakes=%d blockers=%+v err=%v/%v", state, wakes, cur.Blockers, err1, err2)
	})
}

func TestUserFenceCancelsTaskEventMonitor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	db := controlWriteDB(t, dir)

	// Given an in_progress Task with an active event Monitor in its delivery Session.
	var target api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Fenced wait", "assigneeBotId": "default", "status": "in_progress",
	}, &target, http.StatusCreated)
	waitQuiet(t, sessionDB(t, d))
	sid := *target.ResponsibleSessionId
	deadline := time.Now().Add(time.Hour).UnixMilli()
	var m api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{
		"namespace": "ci/local", "objectType": "pull", "objectKey": "99",
		"eventType": "check.success", "revision": "sha-99", "deadlineAt": deadline,
	}, &m)
	monID := strings.TrimPrefix(m.Id, "schedule-")

	// When the Owner stops delivery (fencing the current generation).
	var stopped api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+target.Key, map[string]string{"deliveryAction": "stop"}, &stopped)

	// Then the event Monitor is cancelled and the Task has no blockers.
	var state string
	if err := db.QueryRowContext(t.Context(), `SELECT state FROM monitors WHERE id = ?`, monID).Scan(&state); err != nil || state != "cancelled" {
		t.Fatalf("fenced monitor state = %q, %v; want cancelled", state, err)
	}
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
	if detail.Task.Status != api.TaskStatusReady || len(detail.Blockers) != 0 {
		t.Fatalf("stopped Task = %+v blockers=%+v; want ready with 0 blockers", detail.Task, detail.Blockers)
	}
}

func TestUserTaskWaitMatchesSharedPluginEvent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	db := controlWriteDB(t, dir)
	intake := event.New(db, nil)

	// Given an in_progress Task linked to a Source object and waiting on an event Monitor.
	var target api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Shared plugin wait", "assigneeBotId": "default", "status": "in_progress",
	}, &target, http.StatusCreated)
	waitQuiet(t, sessionDB(t, d))
	if _, err := db.ExecContext(t.Context(), `INSERT INTO task_objects (namespace, object_type, object_key, task_id) VALUES ('github/shared', 'pull', '17', ?)`, target.Id); err != nil {
		t.Fatal(err)
	}
	sid := *target.ResponsibleSessionId
	deadline := time.Now().Add(time.Hour).UnixMilli()
	var m api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{
		"namespace": "github/shared", "objectType": "pull", "objectKey": "17",
		"eventType": "review.approved", "revision": "rev-17", "deadlineAt": deadline,
	}, &m)
	monID := strings.TrimPrefix(m.Id, "schedule-")

	// When a shared Plugin Source emits a trusted event with TaskBotID == "".
	d.setModel(t, "echo")
	receipt, err := intake.Accept(t.Context(), event.Event{
		Namespace: "github/shared", Type: "review.approved", ReceiptKey: "shared-17", ChangeKey: "shared-17",
		Objects: []event.Object{{Type: "pull", Key: "17"}}, Revision: "rev-17",
		OccurredAt: time.Now().UnixMilli(), Content: "Approved", ResolveWait: true, TaskBotID: "",
	})
	if err != nil || receipt.TaskID != target.Id {
		t.Fatalf("shared event routing = %+v, %v; want task %s", receipt, err, target.Id)
	}

	// Then RouteEvent trusts the event for target.AssigneeBotID, fires the Monitor, and clears the blocker.
	eventually(t, "shared plugin event fires Task monitor", func() (bool, any) {
		var state string
		err := db.QueryRowContext(t.Context(), `SELECT state FROM monitors WHERE id = ?`, monID).Scan(&state)
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
		return err == nil && state == "fired" && len(detail.Blockers) == 0,
			fmt.Sprintf("state=%q blockers=%+v err=%v", state, detail.Blockers, err)
	})
}

func TestUserReassignedTaskWaitMatchesEvent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	db := controlWriteDB(t, dir)
	intake := event.New(db, nil)

	// Given a second Bot and a Task initially created for "default" with a linked Source object.
	var beta struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots", map[string]string{
		"name": "Beta", "provider": "faux", "modelId": "tool", "thinkingLevel": "off",
	}, &beta, http.StatusCreated)
	seed, err := intake.Accept(t.Context(), event.Event{
		Namespace: "github/repo", Type: "pull.opened", ReceiptKey: "open-21", ChangeKey: "open-21",
		Objects: []event.Object{{Type: "pull", Key: "21"}}, Revision: "rev-21",
		OccurredAt: time.Now().Add(-time.Minute).UnixMilli(), Content: "PR opened",
		CreateTask: true, TaskBotID: "default", Title: "Reassigned PR",
	})
	if err != nil || seed.TaskID == "" {
		t.Fatalf("seed task: %+v, %v", seed, err)
	}

	// When the Owner reassigns the Task to Beta and starts delivery, and Beta creates an event Monitor.
	var reassigned api.TaskSummary
	d.must(t, http.MethodPatch, "/api/tasks/"+seed.TaskID, map[string]string{
		"assigneeBotId": beta.ID, "status": "in_progress",
	}, &reassigned)
	sid := *reassigned.ResponsibleSessionId
	eventually(t, "Beta delivery session has an execution", func() (bool, any) {
		var execID int64
		err := db.QueryRowContext(t.Context(), `SELECT coalesce(execution_id, 0) FROM sessions WHERE id = ?`, sid).Scan(&execID)
		return err == nil && execID > 0, fmt.Sprintf("execID=%d err=%v", execID, err)
	})
	deadline := time.Now().Add(time.Hour).UnixMilli()
	args := map[string]any{
		"namespace": "github/repo", "objectType": "pull", "objectKey": "21",
		"eventType": "check.success", "revision": "rev-21", "deadlineAt": deadline,
	}
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", beta.ID, sid), map[string]string{
		"id": uuid.NewV7().String(), "text": "monitor_create " + taskJSON(t, args),
	}, nil, http.StatusAccepted)
	var monID string
	eventually(t, "Beta created the event Monitor", func() (bool, any) {
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+reassigned.Key, nil, &detail)
		if len(detail.Blockers) == 1 && detail.Blockers[0].MonitorId != nil {
			monID = strings.TrimPrefix(*detail.Blockers[0].MonitorId, "schedule-")
			return true, detail.Blockers
		}
		return false, detail.Blockers
	})

	// And a trusted event arrives with the Source's original TaskBotID ("default").
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/%s/sessions/%d/settings", beta.ID, sid), map[string]string{"provider": "faux", "modelId": "echo"}, nil)
	if _, err := intake.Accept(t.Context(), event.Event{
		Namespace: "github/repo", Type: "check.success", ReceiptKey: "ci-21", ChangeKey: "ci-21",
		Objects: []event.Object{{Type: "pull", Key: "21"}}, Revision: "rev-21",
		OccurredAt: time.Now().UnixMilli(), Content: "CI passed", ResolveWait: true, TaskBotID: "default",
	}); err != nil {
		t.Fatal(err)
	}

	// Then Beta's event Monitor fires and clears the wait blocker.
	eventually(t, "reassigned Task monitor fires on event", func() (bool, any) {
		var state string
		err := db.QueryRowContext(t.Context(), `SELECT state FROM monitors WHERE id = ?`, monID).Scan(&state)
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+reassigned.Key, nil, &detail)
		return err == nil && state == "fired" && len(detail.Blockers) == 0,
			fmt.Sprintf("state=%q blockers=%+v err=%v", state, detail.Blockers, err)
	})
}

func TestUserCancelledTaskMonitorReconcilesPromptly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	db := controlWriteDB(t, dir)

	// Given an in_progress Task whose delivery Session created an event Monitor and is now idle
	// with next_check_at far in the future.
	var target api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Prompt reconcile on cancel", "assigneeBotId": "default", "status": "in_progress",
	}, &target, http.StatusCreated)
	waitQuiet(t, sessionDB(t, d))
	sid := *target.ResponsibleSessionId
	deadline := time.Now().Add(time.Hour).UnixMilli()
	var m api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{
		"namespace": "ci/local", "objectType": "pull", "objectKey": "55",
		"eventType": "check.success", "revision": "sha-55", "deadlineAt": deadline,
	}, &m)
	d.setModel(t, "echo")
	waitQuiet(t, sessionDB(t, d))

	// Clear any prior attention/recovery state and push next_check_at 20 minutes out so only
	// cancelMonitor's immediate ReconcileReceipt can wake recovery promptly.
	future := time.Now().Add(20 * time.Minute).UnixMilli()
	if _, err := db.ExecContext(t.Context(), `UPDATE tasks SET next_check_at = ?, attention_reason = '', last_milestone_at = ? WHERE id = ?`,
		future, time.Now().UnixMilli(), target.Id); err != nil {
		t.Fatal(err)
	}

	var priorWakes int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE source = 'wake' AND id LIKE 'task-attention:' || ? || ':%:stopped:%'`, target.Id).Scan(&priorWakes); err != nil {
		t.Fatal(err)
	}

	// When the Owner stops the wait Monitor via the Session monitor stop endpoint.
	var cancelled api.Monitor
	d.must(t, http.MethodDelete, fmt.Sprintf("/api/bots/default/sessions/%d/monitors/%s", sid, m.Id), nil, &cancelled)
	if cancelled.State != api.MonitorStateCancelled {
		t.Fatalf("cancelled monitor = %+v; want cancelled", cancelled)
	}

	// Then the Task reconciles immediately without waiting for next_check_at, marking stopped and waking Main.
	eventually(t, "cancelled delivery monitor triggers immediate reconciliation", func() (bool, any) {
		var mainWakes int
		err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE source = 'wake' AND id LIKE 'task-attention:' || ? || ':%:stopped:%'`, target.Id).Scan(&mainWakes)
		var detail api.TaskDetail
		d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
		stopped := detail.Task.AttentionReason != nil && *detail.Task.AttentionReason == "stopped"
		return err == nil && mainWakes == priorWakes+1 && stopped && len(detail.Blockers) == 0,
			fmt.Sprintf("mainWakes=%d prior=%d stopped=%t blockers=%+v err=%v", mainWakes, priorWakes, stopped, detail.Blockers, err)
	})
}
