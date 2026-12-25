package app_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/event"
)

func TestUserWaitMonitorSurvivesSteering(t *testing.T) {
	t.Parallel()
	// Given an idle Task and a manual wait.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Review", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	conn := sessionDB(t, d)
	waitQuiet(t, conn)
	path := "/api/tasks/" + task.Key
	id := *task.ResponsibleSessionId
	monitors := fmt.Sprintf("/api/bots/default/sessions/%d/monitors", id)
	var m api.Monitor
	d.must(t, http.MethodPost, monitors, map[string]any{"taskId": task.Key, "prompt": "Maintainer review", "wait": true}, &m, http.StatusCreated)
	// When the Owner posts a message, the condition survives settlement.
	d.must(t, http.MethodPost, path+"/entries", map[string]string{"content": "New context"}, nil, http.StatusCreated)
	waitQuiet(t, conn)
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Blockers) != 1 || *detail.Task.WorkState != "waiting" || detail.Task.NextCheckAt != nil {
		t.Fatalf("wait lost: %+v", detail.Task)
	}
	// Then only the selected wait resumes once on the same Session.
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, d.srv.URL+monitors+"/"+m.Id, bytes.NewBufferString(`{"action":"resume"}`))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			res, err := d.srv.Client().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			_, _ = io.Copy(io.Discard, res.Body)
			codes[i] = res.StatusCode
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{http.StatusOK, http.StatusConflict}) {
		t.Fatalf("concurrent releases: %v", codes)
	}
	waitQuiet(t, conn)
	var completed int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE session_id=? AND source='task' AND status='done' AND instr(content,?)>0`, id, m.Id).Scan(&completed); err != nil || completed != 1 {
		t.Fatalf("completed %d releases: %v", completed, err)
	}
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Blocked || *detail.Task.ResponsibleSessionId != id {
		t.Fatalf("resume: %+v", detail.Task)
	}
}

func TestUserChecksAWaitWithoutModelTurns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Build", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	waitQuiet(t, conn)
	sid := *task.ResponsibleSessionId
	path := fmt.Sprintf("/api/bots/default/sessions/%d/monitors", sid)
	// Given a read-only check and an independent manual dependency set by Main.
	var manual, check api.Monitor
	taskToolJSON(t, d, d.mainSession(t), "monitor_create", map[string]any{"taskId": task.Key, "wait": true, "prompt": "Owner to release"}, &manual)
	file := filepath.Join(dir, "status")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("old")
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{"wait": true, "prompt": "Wait for build", "command": fmt.Sprintf("cat '%s' || exit 75", file)}, &check)
	key := strings.TrimPrefix(check.Id, "schedule-")
	observe := func(expected string) {
		t.Helper()
		eventually(t, expected, func() (bool, any) {
			var outcome string
			err := conn.QueryRowContext(t.Context(), "SELECT outcome FROM monitors WHERE id=?", key).Scan(&outcome)
			return err == nil && outcome == expected, fmt.Sprint(outcome, err)
		})
	}
	control := func(body map[string]any) { t.Helper(); d.must(t, http.MethodPatch, path+"/"+check.Id, body, nil) }
	observe("baseline recorded")
	if check.IntervalSeconds == nil || *check.IntervalSeconds != 86400 {
		t.Fatalf("default interval: %+v", check)
	}
	waitQuiet(t, conn)
	d.setModel(t, "echo")
	// When the check crosses both limits of ordinary schedules, an unchanged result stays quiet.
	if _, err := conn.ExecContext(t.Context(), "UPDATE monitors SET wait_attempt=101,created_at=1 WHERE id=?", key); err != nil {
		t.Fatal(err)
	}
	control(map[string]any{"action": "check"})
	observe("no change")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	control(map[string]any{"action": "check"})
	observe("check failed: check exited with code 75")
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if len(detail.Blockers) != 2 || detail.Blockers[1].CheckError == nil || detail.Blockers[1].NextCheckAt == nil {
		t.Fatalf("missing retry: %+v", detail.Blockers)
	}
	control(map[string]any{"action": "frequency", "intervalSeconds": 3600})
	control(map[string]any{"action": "frequency", "intervalSeconds": 0})
	d.stop()
	d = startDexWith(t, cfg)
	d.setModel(t, "echo")
	var count int
	countWakes := func() int {
		t.Helper()
		if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE session_id=? AND source='task' AND status='done' AND instr(content,?)>0", sid, key).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if countWakes() != 0 {
		t.Fatal("unchanged or unavailable check woke delivery")
	}
	// Then an explicit check after restart queues exactly one decision and leaves the other wait intact.
	write("new")
	control(map[string]any{"action": "check"})
	observe("check changed")
	waitQuiet(t, conn)
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if countWakes() != 1 || len(detail.Blockers) != 1 || *detail.Blockers[0].MonitorId != manual.Id {
		t.Fatalf("unexpected delivery: %+v", detail)
	}
	d.must(t, http.MethodDelete, path+"/"+manual.Id, nil, nil)
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Blocked || *detail.Task.WorkState != "needs_attention" {
		t.Fatalf("stop: %+v", detail.Task)
	}
}

func TestUserInterruptedWaitDoesNotReplay(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Review", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	waitQuiet(t, conn)
	sid := *task.ResponsibleSessionId
	// Given an ordinary reminder on an idle delivery.
	var timer, check api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{"prompt": "Reminder", "delaySeconds": 600}, &timer)
	waitQuiet(t, conn)
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	if detail.Task.Blocked || *detail.Task.WorkState != "needs_attention" {
		t.Fatalf("reminder masked stopped delivery: %+v", detail.Task)
	}
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{"prompt": "Build result", "command": "exit 10", "wait": true, "paused": true}, &check)
	d.stop()
	// When startup finds an unconfirmed execution.
	key := strings.TrimPrefix(check.Id, "schedule-")
	if _, err := conn.ExecContext(t.Context(), "UPDATE monitors SET running=1,wait_attempt=1,due_at=1,interval_seconds=3600 WHERE id=?", key); err != nil {
		t.Fatal(err)
	}
	d = startDexWith(t, cfg)
	eventually(t, "pause interrupted check", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM monitors WHERE id=? AND running=0 AND wait_attempt=1 AND due_at=0 AND interval_seconds=0 AND outcome LIKE '%interrupted%' AND state='scheduled'", key).Scan(&n)
		return n == 1 && err == nil, fmt.Sprint(n, err)
	})
	// Then stopping the wait leaves the reminder intact.
	d.must(t, http.MethodDelete, fmt.Sprintf("/api/bots/default/sessions/%d/monitors/%s", sid, check.Id), nil, nil)
	var state string
	if err := conn.QueryRowContext(t.Context(), "SELECT state FROM monitors WHERE id=?", strings.TrimPrefix(timer.Id, "schedule-")).Scan(&state); err != nil || state != "scheduled" {
		t.Fatalf("reminder %s: %v", state, err)
	}
}

func TestUserKeepsEventDeadlineAcrossWaitUpgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, AutomationCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Upgrade", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
	waitQuiet(t, conn)
	sid := *task.ResponsibleSessionId
	deadline := time.Now().Add(time.Hour).UnixMilli()
	var m api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{"namespace": "source:ci-local", "objectType": "pull", "objectKey": "1", "eventType": "check.success", "revision": "h1", "deadlineAt": deadline}, &m)
	var other api.Monitor
	taskToolJSON(t, d, sid, "monitor_create", map[string]any{"namespace": "source:ci-local", "objectType": "pull", "objectKey": "2", "eventType": "check.success", "revision": "h1", "deadlineAt": deadline}, &other)
	waitQuiet(t, conn)
	var detail api.TaskDetail
	path := "/api/tasks/" + task.Key
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Blocked || detail.Task.AttentionReason == nil || *detail.Task.AttentionReason != "stopped" {
		t.Fatalf("ordinary Event masked stopped: %+v", detail.Task)
	}
	// Given the previous schema with an idle delivery waiting on this bounded Event.
	d.stop()
	if _, err := conn.ExecContext(t.Context(), `DELETE FROM goose_db_version WHERE version_id=20261225083254; UPDATE tasks SET attention_reason='',next_check_at=NULL`); err != nil {
		t.Fatal(err)
	}
	// When Dex upgrades and restarts, the original deadline remains visible.
	d = startDexWith(t, cfg)
	d.must(t, http.MethodGet, path, nil, &detail)
	if len(detail.Blockers) != 2 || detail.Blockers[0].ExpiresAt == nil || *detail.Blockers[0].ExpiresAt != deadline || *detail.Task.WorkState != "waiting" {
		t.Fatalf("upgrade lost deadline: %+v", detail)
	}
	var list api.ListSessionMonitors200JSONResponse
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d/monitors", sid), nil, &list)
	if len(list.Monitors) != 2 {
		t.Fatalf("upgraded monitors: %+v", list.Monitors)
	}
	for _, item := range list.Monitors {
		if item.Wait == nil || !*item.Wait || item.ExpiresAt == nil || *item.ExpiresAt != deadline || item.DueAt == nil || *item.DueAt != deadline {
			t.Fatalf("hidden deadline: %+v", item)
		}
	}
	// A trusted match still wakes the original Session.
	if _, err := event.New(conn, nil).Accept(t.Context(), event.Event{SubscriptionID: "ci-local", Type: "check.success", ReceiptKey: "upgrade", ChangeKey: "upgrade", Objects: []event.Object{{Type: "pull", Key: "2"}}, Revision: "h1", OccurredAt: time.Now().UnixMilli(), Summary: "passed", TrustedMonitor: true, BotID: "default"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "trusted match wakes delivery", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE session_id=? AND source='task' AND instr(content,?)>0", sid, strings.TrimPrefix(other.Id, "schedule-")).Scan(&n)
		return n == 1 && err == nil, fmt.Sprint(n, err)
	})
	waitQuiet(t, conn)
	d.stop()
	key := strings.TrimPrefix(m.Id, "schedule-")
	if _, err := conn.ExecContext(t.Context(), "UPDATE monitors SET expires_at=1,due_at=1 WHERE id=?", key); err != nil {
		t.Fatal(err)
	}
	// Unmatched expiry releases the dependency and restores stopped attention.
	d = startDexWith(t, cfg)
	eventually(t, "expiry restores stopped attention", func() (bool, any) {
		var cur api.TaskDetail
		d.must(t, http.MethodGet, path, nil, &cur)
		return !cur.Task.Blocked && cur.Task.AttentionReason != nil && *cur.Task.AttentionReason == "stopped", cur.Task
	})
}
