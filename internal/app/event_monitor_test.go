package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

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
			intake := event.New(controlWriteDB(t, dir), nil)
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
			args := map[string]any{"type": "event", "namespace": "ci/local", "objectType": "pull", "objectKey": "8", "eventType": "check.success", "revision": "h1", "deadlineAt": deadline}
			create := func(want string) api.Monitor {
				t.Helper()
				var got api.Monitor
				out := call("monitor_create", args)
				if err := json.Unmarshal([]byte(out), &got); err != nil || string(got.State) != want || !strings.HasPrefix(got.Id, "event-") {
					t.Fatalf("want %s, got %s: %v", want, out, err)
				}
				return got
			}
			args["command"] = "false"
			if got := call("monitor_create", args); !strings.Contains(got, "accepts only") && !strings.Contains(got, "Nothing ran") {
				t.Fatalf("event accepted a command: %s", got)
			}
			delete(args, "command")
			args["objectKey"] = "other"
			if got := call("monitor_create", args); !strings.Contains(got, "object does not belong to the task") {
				t.Fatalf("unlinked object: %s", got)
			}
			args["objectKey"] = "8"
			fired := create("fired")
			if fired.EndedAt == nil || *fired.EndedAt <= when {
				t.Fatalf("missing receipt completion time: %+v", fired)
			}
			args["eventType"] = "lint.success"
			pending := create("scheduled")
			if got := create("scheduled"); got.Id != pending.Id {
				t.Fatalf("duplicate Monitor: %+v", got)
			}
			if got := call("monitor_list", nil); !strings.Contains(got, fired.Id) || !strings.Contains(got, pending.Id) {
				t.Fatalf("list: %s", got)
			}
			if got := call("monitor_stop", map[string]any{"id": pending.Id}); !strings.Contains(got, "cancelled") {
				t.Fatalf("stop: %s", got)
			}
			if got := accept("late-after-stop", "lint.success", "h1", when+4, true, false); got.ResolvedWaits != 0 {
				t.Fatalf("stopped condition resolved: %+v", got)
			}
			var detail api.TaskDetail
			d.must(t, http.MethodGet, "/api/tasks/"+target.Key, nil, &detail)
			if len(detail.Blockers) != 1 || string(detail.Blockers[0].Kind) != "wait" {
				t.Fatalf("cancellation erased required evidence: %+v", detail.Blockers)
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
	taskToolJSON(t, d, main.ID, "monitor_create", map[string]any{"type": "event", "namespace": "ci/local", "objectType": "pull", "objectKey": "8", "eventType": "check.success", "revision": "h1", "deadlineAt": deadline}, &m)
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
