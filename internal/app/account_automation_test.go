package app_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserManagesAccountAutomation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	owner, err := installationTokenForTest(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	createAccount := func(name string) (string, string) {
		t.Helper()
		code, err := account.Create(ctx, conn, "owner", name, "user")
		if err != nil {
			t.Fatal(err)
		}
		token, err := account.Claim(ctx, conn, code)
		if err != nil {
			t.Fatal(err)
		}
		row, err := account.Authenticate(ctx, q, token)
		if err != nil {
			t.Fatal(err)
		}
		return token, row.ID
	}
	member, memberID := createAccount("Member")
	other, otherID := createAccount("Other")
	type modelPlan struct {
		summary string
		entered chan struct{}
		release chan struct{}
	}
	plans := make(chan modelPlan, 1)
	var pending sync.Map
	var modelCalls atomic.Int32
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		var input struct {
			Model    string `json:"model"`
			Messages []struct {
				Role       string `json:"role"`
				ToolCallID string `json:"tool_call_id"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &input) != nil || len(input.Messages) == 0 ||
			input.Model != "member-model" || r.Header.Get("Authorization") != "Bearer member-fixture-key" {
			t.Error("Automation did not use the initiating account's Provider and model")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := input.Messages[len(input.Messages)-1]
		if last.Role == "tool" {
			if !bytes.Contains(body, []byte("Automation report saved.")) {
				t.Error("Automation report tool failed")
			}
			value, ok := pending.LoadAndDelete(last.ToolCallID)
			plan, _ := value.(modelPlan)
			if !ok {
				t.Error("model follow-up is missing its report")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if plan.entered != nil {
				close(plan.entered)
				select {
				case <-plan.release:
				case <-r.Context().Done():
					return
				}
			}
			sseAssistantText(w, "Completed "+plan.summary)
			return
		}
		if !slices.ContainsFunc(input.Tools, func(tool struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}) bool {
			return tool.Function.Name == "automation_report"
		}) {
			t.Error("model did not receive automation_report")
		}
		select {
		case plan := <-plans:
			id := uuid.NewV7().String()
			pending.Store(id, plan)
			args, _ := json.Marshal(map[string]string{"outcome": "changed", "summary": plan.summary})
			sseToolCall(w, id, "automation_report", string(args))
		default:
			t.Error("an unexpected Automation reached the model")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer model.Close()
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable)
		    VALUES ('coder','Coder','owner-fixture','owner-model','owner',1,1);
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable) VALUES
		    ('owner-fixture','Owner endpoint','openai-completions','owner-model',?,'owner-fixture-key',1,0),
		    ('member-fixture','Member endpoint','openai-completions','member-model',?,'member-fixture-key',1,1);
	`, model.URL, model.URL); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{memberID, otherID} {
		for kind, id := range map[string]string{"bot": "coder", "provider": "member-fixture"} {
			if err := (account.Grant{Actor: "owner", User: user, Kind: kind, ID: id}).Set(ctx, conn, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	instance, err := app.Start(ctx, app.Config{
		DataDir: dir, Home: t.TempDir(), AccountProviderTransport: model.Client().Transport,
		AutomationCheck: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	srv := httptest.NewServer(instance.Handler())
	defer srv.Close()
	request := func(token, method, path string, input, out any, want int) {
		t.Helper()
		var data []byte
		if input != nil {
			data, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s (%v)", method, path, res.StatusCode, want, body, err)
		}
		if out != nil {
			if err := json.Unmarshal(body, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const base = "/api/bots/coder"
	const collection = base + "/automations"
	const resultsURL = "/api/automations/results"
	input := automation.Input{
		Name: "Member's private schedule", Prompt: "Check the account fixture", TimeZone: "UTC", Session: "new", Enabled: true,
		Schedule: automation.Schedule{Kind: "every", Minutes: 30},
	}
	request(member, http.MethodPost, collection, input, nil, http.StatusForbidden)
	request(member, http.MethodPost, "/api/automations/preview", map[string]any{"schedule": input.Schedule, "timeZone": input.TimeZone}, nil, http.StatusOK)
	main := func(token, provider, model string) int64 {
		t.Helper()
		var row api.Session
		request(token, http.MethodGet, base+"/sessions/main", nil, &row, http.StatusOK)
		request(token, http.MethodPut, base+"/sessions/"+strconv.FormatInt(row.Id, 10)+"/settings",
			map[string]string{"provider": provider, "modelId": model}, nil, http.StatusOK)
		return row.Id
	}
	memberMain := main(member, "member-fixture", "member-model")
	otherMain := main(other, "member-fixture", "member-model")
	for _, unsafe := range []func(*automation.Input){
		func(a *automation.Input) { a.Cwd = "/host-fixture" },
		func(a *automation.Input) { a.RunnerID = "local" },
		func(a *automation.Input) { a.Notification = &automation.Notification{Mode: "default"} },
		func(a *automation.Input) {
			a.Notification = &automation.Notification{Mode: "target", TargetID: "unbound-fixture"}
		},
	} {
		bad := input
		unsafe(&bad)
		request(member, http.MethodPost, collection, bad, nil, http.StatusForbidden)
	}
	var targets struct {
		Targets []api.AutomationTarget `json:"targets"`
	}
	request(member, http.MethodGet, collection+"/targets", nil, &targets, http.StatusOK)
	if len(targets.Targets) != 1 || targets.Targets[0].Id != memberMain {
		t.Fatalf("member's Automation targets: %+v", targets)
	}
	bound := input
	bound.Session, bound.TargetSessionID = "session", otherMain
	request(member, http.MethodPost, collection, bound, nil, http.StatusNotFound)
	var a automation.Automation
	request(member, http.MethodPost, collection, input, &a, http.StatusCreated)
	path := collection + "/" + a.ID
	dueNow := func() int64 {
		t.Helper()
		due := time.Now().Add(-time.Second).UnixMilli()
		if _, err := conn.ExecContext(ctx, "UPDATE automations SET next_due_at = ? WHERE id = ?", due, a.ID); err != nil {
			t.Fatal(err)
		}
		return due
	}
	waitCursor := func(due int64) {
		t.Helper()
		eventually(t, "Automation scheduler advances the due time", func() (bool, any) {
			row, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: a.ID, BotID: "coder", UserID: memberID})
			if err != nil {
				t.Fatal(err)
			}
			return row.NextDueAt.Int64 > due, row.NextDueAt
		})
	}
	runNow := func(plan modelPlan) automation.Run {
		t.Helper()
		plans <- plan
		var r automation.Run
		request(member, http.MethodPost, path+"/run", nil, &r, http.StatusAccepted)
		if r.Status != "running" || r.SessionID == 0 {
			t.Fatalf("Automation not accepted: %+v", r)
		}
		return r
	}
	runs := func() []automation.Run {
		var out struct {
			Runs []automation.Run `json:"runs"`
		}
		request(member, http.MethodGet, path+"/runs", nil, &out, http.StatusOK)
		return out.Runs
	}
	waitRun := func(id string, status string) automation.Run {
		t.Helper()
		var result automation.Run
		eventually(t, "Automation settles as "+status, func() (bool, any) {
			items := runs()
			for _, row := range items {
				if row.ID == id && row.Status == status {
					result = row
					return true, row
				}
			}
			return false, items
		})
		return result
	}
	results := func(token string, includeDismissed bool) []automation.Result {
		var out struct {
			Results []automation.Result `json:"results"`
		}
		path := resultsURL
		if includeDismissed {
			path += "?includeDismissed=true"
		}
		request(token, http.MethodGet, path, nil, &out, http.StatusOK)
		return out.Results
	}
	manual := runNow(modelPlan{summary: "manual private result"})
	if r := waitRun(manual.ID, "done"); r.Summary != "manual private result" || r.DueAt != 0 {
		t.Fatalf("manual run: %+v", r)
	}
	row, err := q.GetSession(ctx, manual.SessionID)
	if err != nil || row.UserID != memberID || row.ID == memberMain || !row.ExecutionID.Valid {
		t.Fatalf("manual run workspace: %+v (%v)", row, err)
	}
	runtime, err := q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: memberID, BotID: "coder"})
	if err != nil {
		t.Fatal(err)
	}
	nativePath := filepath.Join(dir, "users", memberID, "agents", runtime, "state.sqlite")
	if _, err := os.Stat(nativePath); err != nil {
		t.Fatalf("Automation runtime file: %v", err)
	}
	for _, token := range []string{owner, other} {
		for _, url := range []string{"/api/automations", collection} {
			var out struct {
				Automations []automation.Automation `json:"automations"`
			}
			request(token, http.MethodGet, url, nil, &out, http.StatusOK)
			if len(out.Automations) != 0 {
				t.Fatalf("foreign list is not empty: %+v", out)
			}
		}
		request(token, http.MethodGet, path, nil, nil, http.StatusNotFound)
		request(token, http.MethodPut, path, input, nil, http.StatusNotFound)
		request(token, http.MethodDelete, path, nil, nil, http.StatusNotFound)
		request(token, http.MethodPost, path+"/run", nil, nil, http.StatusNotFound)
		request(token, http.MethodGet, path+"/runs", nil, nil, http.StatusNotFound)
		request(token, http.MethodPost, resultsURL+"/"+manual.ID+"/read", nil, nil, http.StatusNotFound)
		request(token, http.MethodPost, resultsURL+"/"+manual.ID+"/dismiss", nil, nil, http.StatusNotFound)
		if out := results(token, true); len(out) != 0 {
			t.Fatalf("foreign results: %+v", out)
		}
	}
	input.Session, input.TargetSessionID = "session", memberMain
	request(member, http.MethodPut, path, input, nil, http.StatusOK)
	request(member, http.MethodGet, path, nil, &a, http.StatusOK)
	if a.TargetSessionID != memberMain || a.Name != input.Name {
		t.Fatalf("updated Automation: %+v", a)
	}
	plans <- modelPlan{summary: "scheduled private result"}
	due := dueNow()
	waitCursor(due)
	var scheduledID string
	eventually(t, "scheduled result belongs to the bound Session", func() (bool, any) {
		items := runs()
		for _, r := range items {
			if r.DueAt == due && r.Status == "done" && r.SessionID == memberMain && r.Summary == "scheduled private result" {
				scheduledID = r.ID
				return true, r
			}
		}
		return false, items
	})
	request(member, http.MethodPost, resultsURL+"/"+manual.ID+"/read", nil, nil, http.StatusOK)
	request(member, http.MethodPost, resultsURL+"/"+scheduledID+"/read", nil, nil, http.StatusOK)
	if out := results(member, false); !slices.ContainsFunc(out, func(r automation.Result) bool {
		return r.RunID == manual.ID && r.Read && r.Summary == "manual private result"
	}) {
		t.Fatalf("read marker or result missing: %+v", out)
	}
	request(member, http.MethodPost, resultsURL+"/"+manual.ID+"/dismiss", nil, nil, http.StatusOK)
	if len(results(member, false)) != 1 || len(results(member, true)) != 2 {
		t.Fatal("dismissed Automation result did not follow the includeDismissed setting")
	}

	for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "member-fixture"}} {
		plan := modelPlan{summary: "late " + resource.kind + " result", entered: make(chan struct{}), release: make(chan struct{})}
		old := runNow(plan)
		select {
		case <-plan.entered:
		case <-ctx.Done():
			t.Fatal("Automation did not reach the post-report model request")
		}
		row, err := q.GetAutomationRun(ctx, old.ID)
		if err != nil || row.Summary != plan.summary {
			t.Fatalf("provisional report: %+v, %v", row, err)
		}
		grant := account.Grant{Actor: "owner", User: memberID, Kind: resource.kind, ID: resource.id}
		if err := grant.Set(ctx, conn, false); err != nil {
			t.Fatal(err)
		}
		calls := modelCalls.Load()
		request(member, http.MethodPost, path+"/run", nil, nil, http.StatusForbidden)
		request(member, http.MethodPut, path, input, nil, http.StatusForbidden)
		request(member, http.MethodDelete, path, nil, nil, http.StatusForbidden)
		request(member, http.MethodPost, resultsURL+"/"+manual.ID+"/read", nil, nil, http.StatusForbidden)
		if oldResults := results(member, true); len(oldResults) != 2 {
			t.Fatalf("revocation removed history or exposed a provisional result: %+v", oldResults)
		}
		if items := runs(); slices.ContainsFunc(items, func(r automation.Run) bool {
			return r.ID == old.ID && (r.Outcome != "" || r.Summary != "")
		}) {
			t.Fatalf("run history exposed a provisional result: %+v", items)
		}
		assertSkippedSchedule := func() {
			t.Helper()
			due := dueNow()
			waitCursor(due)
			if !slices.ContainsFunc(runs(), func(r automation.Run) bool {
				return r.DueAt == due && r.Status == "skipped" && r.SessionID == 0 &&
					r.Reason == "save the Automation to authorize its schedule" && r.Summary == ""
			}) || modelCalls.Load() != calls {
				t.Fatal("revoked schedule did not record a skip without starting an Automation")
			}
		}
		assertSkippedSchedule()
		if err := grant.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
		close(plan.release)
		denied := waitRun(old.ID, "skipped")
		sub, err := q.GetSubmission(ctx, old.ID)
		if err != nil || sub.Status != "unanswered" || sub.Answer.Valid || sub.Reason.String != account.ErrDenied.Error() ||
			denied.Reason != account.ErrDenied.Error() || denied.Summary != "" {
			t.Fatalf("late Automation result: %+v, %+v, %v", denied, sub, err)
		}
		assertSkippedSchedule()
		if len(results(member, true)) != 2 {
			t.Fatal("replacement grant delivered the old result")
		}
		request(member, http.MethodPut, path, input, nil, http.StatusOK)
	}
	fresh := runNow(modelPlan{summary: "fresh private result"})
	if done := waitRun(fresh.ID, "done"); done.Summary != "fresh private result" {
		t.Fatalf("fresh Automation after authorization: %+v", done)
	}
	request(member, http.MethodDelete, path, nil, nil, http.StatusOK)
	request(member, http.MethodGet, path, nil, nil, http.StatusNotFound)
}
