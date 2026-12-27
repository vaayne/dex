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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserManagesAccountEventSubscriptions(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	owner, err := account.Initialize(ctx, dir, confirmTestRecovery)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	newUser := func(name string) (string, string) {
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
	member, memberID := newUser("Member")
	other, otherID := newUser("Other")

	type pause struct{ arrived, release chan struct{} }
	var waitForResponse atomic.Pointer[pause]
	var calls atomic.Int32
	eventID := regexp.MustCompile(`Event IDs: \[\\?"([0-9a-f-]{36})`)
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct {
			Model    string `json:"model"`
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(data, &in) != nil || len(in.Messages) == 0 ||
			in.Model != "member-model" || r.Header.Get("Authorization") != "Bearer member-event-fixture" {
			t.Error("Event Session did not use the initiating account's model")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if in.Messages[len(in.Messages)-1].Role == "tool" {
			if !bytes.Contains(data, []byte("Report recorded for settlement.")) {
				t.Error("Event report tool did not record the report")
			}
			if wait := waitForResponse.Swap(nil); wait != nil {
				close(wait.arrived)
				select {
				case <-wait.release:
				case <-r.Context().Done():
					return
				}
			}
			sseAssistantText(w, "Event report completed.")
			return
		}
		matches := eventID.FindAllSubmatch(data, -1)
		if len(matches) == 0 || len(in.Tools) != 2 || !slices.ContainsFunc(in.Tools, func(tool struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}) bool {
			return tool.Function.Name == "event_report"
		}) {
			t.Error("Event Session did not bind the cited Events and sorting tools")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		args, _ := json.Marshal(map[string]any{"eventIds": []string{string(matches[len(matches)-1][1])}, "reason": "Needs member review"})
		sseToolCall(w, uuid.NewV7().String(), "event_report", string(args))
	}))
	defer model.Close()
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable)
		    VALUES ('coder','Coder','owner-fixture','owner-model','owner',1,1);
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable) VALUES
		    ('owner-fixture','Owner endpoint','openai-completions','owner-model',?,'owner-event-fixture',1,0),
		    ('member-fixture','Member endpoint','openai-completions','member-model',?,'member-event-fixture',1,1);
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
		AccountMode: true, DataDir: dir, Home: t.TempDir(), AccountProviderTransport: model.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	srv := httptest.NewServer(instance.Handler())
	defer srv.Close()
	request := func(token, method, path string, input, out any, want int) []byte {
		t.Helper()
		var data []byte
		if input != nil {
			var err error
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
		return body
	}
	const collection = "/api/settings/events"
	const holds = "/api/events/held"
	const fixtureSecret = "member-webhook-fixture-key"
	const otherSecret = "other-webhook-fixture-key"
	request(member, http.MethodGet, collection, nil, nil, http.StatusOK)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO plugins (name,enabled) VALUES ('rss',1);
		INSERT INTO event_subscriptions (id,plugin_name,name,enabled,config,bot_id,mode,interval_seconds,user_id)
		  VALUES ('existing-rss','rss','Member archive',1,'{}','coder','collect',0,?);
		INSERT INTO subscription_articles (subscription_id,article_id,title,url,summary,published,body,status)
		  VALUES ('existing-rss','article','Archived item','','',1,'Private archived article','ready');
	`, memberID); err != nil {
		t.Fatal(err)
	}
	archive := collection + "/existing-rss/archive"
	archiveRead := map[string]any{"action": "read", "article": "article", "offset": 0}
	body := request(member, http.MethodPost, archive, archiveRead, nil, http.StatusOK)
	if !bytes.Contains(body, []byte("Private archived article")) {
		t.Fatal("account could not read its existing archive")
	}
	request(owner, http.MethodPost, archive, archiveRead, nil, http.StatusNotFound)
	request(other, http.MethodPost, archive, archiveRead, nil, http.StatusNotFound)
	request(member, http.MethodPost, archive, map[string]any{"action": "refresh", "article": "", "offset": 0}, nil, http.StatusForbidden)

	for _, token := range []string{member, other} {
		var main api.Session
		request(token, http.MethodGet, "/api/bots/coder/sessions/main", nil, &main, http.StatusOK)
		request(token, http.MethodPut, "/api/bots/coder/sessions/"+strconv.FormatInt(main.Id, 10)+"/settings",
			map[string]string{"provider": "member-fixture", "modelId": "member-model"}, nil, http.StatusOK)
	}
	settings := api.EventSubscriptionSettings{Name: "Private Events", Config: api.PluginConfig{}, Enabled: true,
		Processing: &api.EventSubscriptionProcessing{Mode: "realtime"}}
	input := api.CreateEventSubscriptionInput{Name: settings.Name, Config: settings.Config, Enabled: settings.Enabled,
		Processing: settings.Processing, BotId: "coder", Plugin: "webhook"}
	unsafe := input
	unsafe.Plugin = "custom-fixture"
	request(member, http.MethodPost, collection, unsafe, nil, http.StatusForbidden)
	var subscription, otherSub api.EventSubscription
	request(member, http.MethodPost, collection, input, &subscription, http.StatusCreated)
	otherInput := input
	otherInput.Processing = &api.EventSubscriptionProcessing{Mode: "collect"}
	request(other, http.MethodPost, collection, otherInput, &otherSub, http.StatusCreated)
	if subscription.HookPath == nil || otherSub.HookPath == nil || subscription.SessionId == 0 {
		t.Fatal("missing account webhook or Event Session")
	}
	path, otherPath := collection+"/"+subscription.Id, collection+"/"+otherSub.Id
	request(member, http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": fixtureSecret}, nil, http.StatusNoContent)
	request(other, http.MethodPut, otherPath+"/secrets/webhookSecret", map[string]string{"value": otherSecret}, nil, http.StatusNoContent)
	request(member, http.MethodPut, path+"/preferences", map[string]string{"text": "Personal sorting preferences"}, nil, http.StatusOK)
	var preferences api.EventSubscriptionPreferences
	request(member, http.MethodGet, path+"/preferences", nil, &preferences, http.StatusOK)
	if preferences.Text != "Personal sorting preferences" {
		t.Fatalf("member preferences: %+v", preferences)
	}
	view := request(member, http.MethodGet, path, nil, &subscription, http.StatusOK)
	if bytes.Contains(view, []byte(fixtureSecret)) || !slices.Equal(subscription.ConfiguredSecrets, []string{"webhookSecret"}) {
		t.Fatal("subscription response exposed a credential or omitted its name")
	}
	request(member, http.MethodPost, path+"/preview", nil, nil, http.StatusBadRequest)
	var sess api.EventSubscriptionSession
	request(member, http.MethodGet, path+"/session", nil, &sess, http.StatusOK)
	if sess.SessionId != subscription.SessionId || !sess.ReadOnly {
		t.Fatalf("Event Session projection: %+v", sess)
	}
	history := "/api/bots/coder/sessions/" + strconv.FormatInt(sess.SessionId, 10) + "/history?before=9000000000000"

	deliver := func(hook, secret, key string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"type": "calendar.changed", "changeKey": key, "title": "Member event " + key,
			"summary": "Details for " + key, "occurredAt": time.Now().UTC().Format(time.RFC3339),
			"objects": []map[string]string{{"type": "ticket", "key": key}},
		})
		if err != nil {
			t.Fatal(err)
		}
		signedPluginDelivery(t, &dex{srv: srv}, hook, secret, key, string(body), want)
	}
	deliver(*subscription.HookPath, otherSecret, "wrong", http.StatusUnauthorized)
	deliver(*otherSub.HookPath, fixtureSecret, "wrong", http.StatusUnauthorized)
	deliver(*subscription.HookPath, fixtureSecret, "attach", http.StatusNoContent)
	waitHeld := func(key string) api.HeldEvent {
		t.Helper()
		var found api.HeldEvent
		eventually(t, "Event enters the member's held queue", func() (bool, any) {
			var out api.ListHeldEvents200JSONResponse
			request(member, http.MethodGet, holds, nil, &out, http.StatusOK)
			for _, row := range out.Events {
				if row.Content == "Details for "+key {
					found = row
					return true, row
				}
			}
			return false, out.Events
		})
		return found
	}
	attach := waitHeld("attach")
	request(member, http.MethodGet, history, nil, nil, http.StatusOK)
	runtime, err := q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: memberID, BotID: "coder"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "users", memberID, "agents", runtime, "state.sqlite")); err != nil {
		t.Fatalf("member Event workspace: %v", err)
	}
	var task api.TaskSummary
	request(member, http.MethodPost, "/api/tasks", api.TaskCreate{AssigneeBotId: "coder", Title: "Event follow-up"}, &task, http.StatusCreated)
	link := map[string]string{"botId": "coder", "taskId": task.Id}
	for _, token := range []string{owner, other} {
		var listed api.EventSubscriptionList
		request(token, http.MethodGet, collection, nil, &listed, http.StatusOK)
		if slices.ContainsFunc(listed.Events, func(row api.EventSubscription) bool { return row.Id == subscription.Id }) {
			t.Fatal("foreign subscription appears in list")
		}
		for _, suffix := range []string{"", "/deliveries", "/session", "/preferences"} {
			request(token, http.MethodGet, path+suffix, nil, nil, http.StatusNotFound)
		}
		request(token, http.MethodGet, history, nil, nil, http.StatusNotFound)
		request(token, http.MethodPut, path, settings, nil, http.StatusNotFound)
		request(token, http.MethodDelete, path, nil, nil, http.StatusNotFound)
		request(token, http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": otherSecret}, nil, http.StatusNotFound)
		request(token, http.MethodPut, path+"/preferences", map[string]string{"text": "foreign"}, nil, http.StatusNotFound)
		request(token, http.MethodPost, path+"/archive", map[string]any{"action": "list", "article": "", "offset": 0}, nil, http.StatusNotFound)
		request(token, http.MethodPost, path+"/preview", nil, nil, http.StatusNotFound)
		request(token, http.MethodPost, path+"/retry", nil, nil, http.StatusNotFound)
		var held api.ListHeldEvents200JSONResponse
		request(token, http.MethodGet, holds, nil, &held, http.StatusOK)
		if held.Total != 0 {
			t.Fatal("foreign Held Event appears in list")
		}
		request(token, http.MethodPost, holds+"/"+attach.Id+"/attach", link, nil, http.StatusNotFound)
		request(token, http.MethodPost, holds+"/"+attach.Id+"/dismiss", nil, nil, http.StatusNotFound)
	}
	var foreignTask api.TaskSummary
	request(other, http.MethodPost, "/api/tasks", api.TaskCreate{AssigneeBotId: "coder", Title: "Other follow-up"}, &foreignTask, http.StatusCreated)
	request(member, http.MethodPost, holds+"/"+attach.Id+"/attach", map[string]string{"botId": "coder", "taskId": foreignTask.Id}, nil, http.StatusNotFound)
	request(member, http.MethodPost, holds+"/"+attach.Id+"/attach", link, nil, http.StatusNoContent)
	readTask := request(member, http.MethodGet, "/api/tasks/"+task.Key, nil, nil, http.StatusOK)
	if !bytes.Contains(readTask, []byte("Details for attach")) {
		t.Fatal("the attached Event did not appear on the member's Task Timeline")
	}
	deliver(*subscription.HookPath, fixtureSecret, "dismiss", http.StatusNoContent)
	dismiss := waitHeld("dismiss")
	request(member, http.MethodPost, holds+"/"+dismiss.Id+"/dismiss", nil, nil, http.StatusNoContent)

	// A held Event stays readable after revocation, with disposal blocked.
	deliver(*subscription.HookPath, fixtureSecret, "preserve", http.StatusNoContent)
	preserved := waitHeld("preserve")

	for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "member-fixture"}} {
		wait := &pause{arrived: make(chan struct{}), release: make(chan struct{})}
		waitForResponse.Store(wait)
		deliver(*subscription.HookPath, fixtureSecret, resource.kind, http.StatusNoContent)
		select {
		case <-wait.arrived:
		case <-ctx.Done():
			t.Fatal("Event did not reach its post-report model request")
		}
		row, err := q.GetOpenEventSubscriptionBatch(ctx, subscription.Id)
		if err != nil || !row.ReportEventIds.Valid {
			t.Fatalf("missing provisional Event report: %+v (%v)", row, err)
		}
		grant := account.Grant{Actor: "owner", User: memberID, Kind: resource.kind, ID: resource.id}
		if err := grant.Set(ctx, conn, false); err != nil {
			t.Fatal(err)
		}
		marked := calls.Load()
		deliver(*subscription.HookPath, fixtureSecret, "revoked-"+resource.kind, http.StatusNotFound)
		request(member, http.MethodPost, path+"/retry", nil, nil, http.StatusForbidden)
		request(member, http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": otherSecret}, nil, http.StatusForbidden)
		request(member, http.MethodPost, holds+"/"+preserved.Id+"/attach", link, nil, http.StatusForbidden)
		request(member, http.MethodPost, holds+"/"+preserved.Id+"/dismiss", nil, nil, http.StatusForbidden)
		request(member, http.MethodGet, path+"/deliveries", nil, nil, http.StatusOK)
		if got := waitHeld("preserve"); got.Id != preserved.Id {
			t.Fatal("revocation changed Held Event history")
		}
		if err := grant.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
		close(wait.release)
		eventually(t, "revoked Event input settled without an answer", func() (bool, any) {
			sub, err := q.GetSubmission(ctx, row.SubmissionID.String)
			return err == nil && sub.Status == "unanswered" && !sub.Answer.Valid && sub.Reason.String == account.ErrDenied.Error(), sub.Status
		})
		deliver(*subscription.HookPath, fixtureSecret, "regranted-"+resource.kind, http.StatusNotFound)
		request(member, http.MethodPost, path+"/retry", nil, nil, http.StatusForbidden)
		var held api.ListHeldEvents200JSONResponse
		request(member, http.MethodGet, holds, nil, &held, http.StatusOK)
		if held.Total != 1 || calls.Load() != marked {
			t.Fatalf("replacement grant revived the revoked Event: held=%d", held.Total)
		}
		request(member, http.MethodPut, path, settings, nil, http.StatusOK)
	}
	deliver(*subscription.HookPath, fixtureSecret, "after-save", http.StatusNoContent)
	waitHeld("after-save")

	scheduled := settings
	scheduled.Processing = &api.EventSubscriptionProcessing{Mode: "scheduled", IntervalSeconds: new(3600)}
	request(member, http.MethodPut, path, scheduled, nil, http.StatusOK)
	deliver(*subscription.HookPath, fixtureSecret, "explicit-retry", http.StatusNoContent)
	request(member, http.MethodPost, path+"/retry", nil, nil, http.StatusOK)
	waitHeld("explicit-retry")
	var delivered api.EventDeliveryPage
	request(member, http.MethodGet, path+"/deliveries", nil, &delivered, http.StatusOK)
	if len(delivered.Events) != 7 || strings.Contains(string(view), otherSecret) {
		t.Fatalf("member delivered Events: %d", len(delivered.Events))
	}
	request(member, http.MethodDelete, path, nil, nil, http.StatusNoContent)
	request(member, http.MethodGet, path, nil, nil, http.StatusNotFound)
	request(member, http.MethodGet, path+"/session", nil, nil, http.StatusOK)
}
