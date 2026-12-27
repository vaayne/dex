package app_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func TestUserStartsPrivateTaskFromAccountBoard(t *testing.T) {
	t.Parallel()
	// Given an owner and a member who share a Bot and a Provider.
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	dir := t.TempDir()
	ownerToken, err := account.Initialize(ctx, dir, confirmTestRecovery)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	code, err := account.Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := account.Claim(ctx, conn, code)
	if err != nil {
		t.Fatal(err)
	}
	member, err := account.Authenticate(ctx, sqlc.New(conn), memberToken)
	if err != nil {
		t.Fatal(err)
	}

	otherCode, err := account.Create(ctx, conn, "owner", "Other member", "user")
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := account.Claim(ctx, conn, otherCode)
	if err != nil {
		t.Fatal(err)
	}
	other, err := account.Authenticate(ctx, sqlc.New(conn), otherToken)
	if err != nil {
		t.Fatal(err)
	}

	type toolCall struct {
		name, id string
		args     any
		offered  chan bool
		release  <-chan struct{}
	}
	calls := make(chan toolCall, 1)
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(body, &input); err != nil || len(input.Messages) == 0 {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if input.Messages[len(input.Messages)-1].Role == "tool" {
			_, _ = fmt.Fprint(w, `data: {"id":"board-turn","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":"Tool complete"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		var call toolCall
		select {
		case call = <-calls:
		default:
			t.Error("unexpected model request without a queued Task tool call")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		registered := false
		for _, tool := range input.Tools {
			registered = registered || tool.Function.Name == call.name
		}
		call.offered <- registered
		if call.release != nil {
			select {
			case <-call.release:
			case <-r.Context().Done():
				return
			}
		}
		args, err := json.Marshal(call.args)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintf(w, `data: {"id":"board-turn","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", call.id, call.name, args)
	}))
	t.Cleanup(model.Close)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable)
		    VALUES ('coder','Coder','fixture','test','owner',1,1);
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable)
		    VALUES ('fixture','Fixture','openai-completions','test',?,'fixture',1,1);
	`, model.URL); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{member.ID, other.ID} {
		for kind, id := range map[string]string{"bot": "coder", "provider": "fixture"} {
			if err := (account.Grant{Actor: "owner", User: user, Kind: kind, ID: id}).Set(ctx, conn, true); err != nil {
				t.Fatal(err)
			}
		}
	}

	config := app.Config{DataDir: dir, Home: t.TempDir(), AccountMode: true, AccountProviderTransport: model.Client().Transport}
	var instance *app.App
	var srv *httptest.Server
	open := func() {
		t.Helper()
		var err error
		instance, err = app.Start(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		srv = httptest.NewServer(instance.Handler())
	}
	closeApp := func() {
		if srv != nil {
			srv.Close()
			srv = nil
		}
		if instance != nil {
			err := instance.Close()
			instance = nil
			if err != nil {
				t.Error(err)
			}
		}
	}
	open()
	t.Cleanup(closeApp)
	request := func(token, method, path string, input any, want int, output any) []byte {
		t.Helper()
		var encoded []byte
		if input != nil {
			var err error
			encoded, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(encoded))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, want, body)
		}
		if output != nil {
			if err := json.Unmarshal(body, output); err != nil {
				t.Fatal(err)
			}
		}
		return body
	}

	const botPath = "/api/bots/coder"
	sessionPath := func(id int64) string { return fmt.Sprintf("%s/sessions/%d", botPath, id) }
	main := func(token string) api.Session {
		t.Helper()
		var out api.Session
		request(token, http.MethodGet, botPath+"/sessions/main", nil, http.StatusOK, &out)
		request(token, http.MethodPut, sessionPath(out.Id)+"/settings", map[string]string{"provider": "fixture", "modelId": "test"}, http.StatusOK, nil)
		return out
	}
	memberMain := main(memberToken)
	ownerMain := main(ownerToken)
	otherMain := main(otherToken)
	queue := func(name, id string, args any, release <-chan struct{}) <-chan bool {
		t.Helper()
		offered := make(chan bool, 1)
		calls <- toolCall{name: name, id: id, args: args, offered: offered, release: release}
		return offered
	}
	waitOffered := func(name string, offered <-chan bool) {
		t.Helper()
		select {
		case ok := <-offered:
			if !ok {
				t.Fatalf("model request did not offer %s", name)
			}
		case <-ctx.Done():
			t.Fatalf("model did not request %s", name)
		}
	}
	waitTool := func(token string, session int64, callID string) engine.Item {
		t.Helper()
		var result engine.Item
		eventually(t, "durable tool output "+callID, func() (bool, any) {
			var page engine.History
			request(token, http.MethodGet, sessionPath(session)+"/history?before=9000000000000", nil, http.StatusOK, &page)
			for _, row := range page.Items {
				if row.Kind == "tool" && row.ID == callID && row.EntryID > 0 && row.Output != "" {
					result = row
					return true, row
				}
			}
			return false, page.Items
		})
		return result
	}
	runMain := func(token string, session int64, name string, args any) engine.Item {
		t.Helper()
		id := uuid.NewV7().String()
		offered := queue(name, id, args, nil)
		request(token, http.MethodPost, sessionPath(session)+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Apply this Task operation"}, http.StatusAccepted, nil)
		waitOffered(name, offered)
		return waitTool(token, session, id)
	}
	create := func(title string) api.TaskSummary {
		t.Helper()
		var out api.TaskSummary
		request(memberToken, http.MethodPost, "/api/tasks", api.TaskCreate{AssigneeBotId: "coder", Title: title}, http.StatusCreated, &out)
		if out.Status != "ready" || out.ResponsibleSessionId != nil {
			t.Fatalf("new Task: %+v", out)
		}
		return out
	}
	start := func(card api.TaskSummary) int64 {
		t.Helper()
		var out api.TaskSummary
		request(memberToken, http.MethodPatch, "/api/tasks/"+card.Key, map[string]string{"status": "in_progress"}, http.StatusOK, &out)
		if out.ResponsibleSessionId == nil || *out.ResponsibleSessionId == memberMain.Id {
			t.Fatalf("no independent Delivery Session: %+v", out)
		}
		return *out.ResponsibleSessionId
	}
	getTask := func(card api.TaskSummary) api.TaskDetail {
		t.Helper()
		var detail api.TaskDetail
		request(memberToken, http.MethodGet, "/api/tasks/"+card.Key, nil, http.StatusOK, &detail)
		return detail
	}
	control := sqlc.New(conn)
	waitReceipt := func(taskID string, session int64) sqlc.Submission {
		t.Helper()
		var result sqlc.Submission
		eventually(t, "settled Task receipt", func() (bool, any) {
			err := conn.QueryRowContext(ctx, `
				SELECT id, user_id, status, reason, answer
				FROM submissions WHERE user_id = ? AND session_id = ? AND source = 'task'
				  AND id IN (SELECT submission_id FROM task_inputs WHERE task_id = ?)
				ORDER BY created_at DESC, id DESC LIMIT 1
			`, member.ID, session, taskID).Scan(&result.ID, &result.UserID, &result.Status, &result.Reason, &result.Answer)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			return result.Status != "" && result.Status != "pending", result
		})
		return result
	}
	const privateTitle = "Member keeps this Task private"
	card := create(privateTitle)
	// A historical link to Main does not make it the Delivery Session.
	if n, err := control.LinkTaskSession(ctx, sqlc.LinkTaskSessionParams{
		TaskID: card.Id, SessionID: memberMain.Id, LinkedAt: time.Now().UnixMilli(),
	}); err != nil || n != 1 {
		t.Fatalf("link Main to the ready Task: %d rows, %v", n, err)
	}
	// When the member starts delivery through the Board.
	postOffered := queue("task_post", "delivery-note", tasktools.TaskPostArgs{ID: card.Id, Content: "written by this delivery"}, nil)
	delivery := start(card)
	waitOffered("task_post", postOffered)
	// Then the delivery has its own Session and only the member can read it.
	conv, err := control.GetSession(ctx, delivery)
	if err != nil || conv.UserID != member.ID || conv.BotID != "coder" || conv.ChannelKey == "main" || !conv.ExecutionID.Valid {
		t.Fatalf("delivery principal: %+v, %v", conv, err)
	}
	var delivered api.Session
	request(memberToken, http.MethodGet, sessionPath(delivery), nil, http.StatusOK, &delivered)
	if delivered.Id != delivery || delivered.Main {
		t.Fatalf("delivery view: %+v", delivered)
	}
	if result := waitTool(memberToken, delivery, "delivery-note"); result.Status != "done" {
		t.Fatalf("delivery post: %+v", result)
	}
	first := waitReceipt(card.Id, delivery)
	if first.Status != "done" {
		t.Fatalf("first receipt: %+v", first)
	}

	for _, user := range []struct {
		token string
		main  int64
	}{{ownerToken, ownerMain.Id}, {otherToken, otherMain.Id}} {
		path := "/api/tasks/" + card.Id
		for _, call := range []struct {
			method, path string
			input        any
		}{
			{http.MethodGet, path, nil},
			{http.MethodPatch, path, map[string]string{"title": "Foreign title"}},
			{http.MethodPost, path + "/entries", map[string]string{"content": "Foreign Timeline"}},
			{http.MethodGet, sessionPath(delivery), nil},
			{http.MethodGet, sessionPath(delivery) + "/history?before=9000000000000", nil},
		} {
			body := request(user.token, call.method, call.path, call.input, http.StatusNotFound, nil)
			if bytes.Contains(body, []byte(privateTitle)) || bytes.Contains(body, []byte("written by this delivery")) {
				t.Fatalf("foreign %s %s disclosed Task content: %s", call.method, call.path, body)
			}
		}
		list := runMain(user.token, user.main, "task_list", tasktools.TaskListArgs{})
		if list.Status != "done" || list.Output != "[]" {
			t.Fatalf("foreign Task list: %+v", list)
		}
		for _, call := range []struct {
			name string
			args any
		}{
			{"task_read", tasktools.TaskReadArgs{ID: card.Id}},
			{"task_update", tasktools.TaskUpdateArgs{ID: card.Id, Title: "Foreign title"}},
			{"task_post", tasktools.TaskPostArgs{ID: card.Id, Content: "Foreign Timeline"}},
		} {
			out := runMain(user.token, user.main, call.name, call.args)
			if out.Status != "error" || !strings.Contains(out.Output, "no Task has this ID or key") || strings.Contains(out.Output, privateTitle) {
				t.Fatalf("foreign %s: %+v", call.name, out)
			}
		}
	}

	const boardNote = "Owner of the Task wrote from Board"
	updateOffered := queue("task_update", "delivery-review", tasktools.TaskUpdateArgs{ID: card.Id, Status: "in_review", Result: "Board review result"}, nil)
	request(memberToken, http.MethodPost, "/api/tasks/"+card.Key+"/entries", map[string]string{"content": boardNote}, http.StatusCreated, nil)
	waitOffered("task_update", updateOffered)
	if result := waitTool(memberToken, delivery, "delivery-review"); result.Status != "done" {
		t.Fatalf("delivery update: %+v", result)
	}
	detail := getTask(card)
	if detail.Task.Status != "in_review" || detail.Task.Title != privateTitle || detail.Task.AcceptanceResult == nil || *detail.Task.AcceptanceResult != "Board review result" ||
		!slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "written by this delivery" && e.ActorBotId == "coder" }) ||
		!slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == boardNote }) ||
		slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "Foreign Timeline" }) {
		t.Fatalf("member's Timeline: %+v", detail)
	}

	if result := runMain(memberToken, memberMain.Id, "task_read", tasktools.TaskReadArgs{ID: card.Id}); result.Status != "done" || !strings.Contains(result.Output, privateTitle) {
		t.Fatalf("member read: %+v", result)
	}
	if result := runMain(memberToken, memberMain.Id, "task_new", tasktools.TaskNewArgs{Title: "Created by member's Main"}); result.Status != "done" {
		t.Fatalf("member new: %+v", result)
	} else {
		var task tasktools.TaskInfo
		if err := json.Unmarshal([]byte(result.Output), &task); err != nil {
			t.Fatalf("member new output: %s (%v)", result.Output, err)
		}
		var detail api.TaskDetail
		request(memberToken, http.MethodGet, "/api/tasks/"+task.ID, nil, http.StatusOK, &detail)
		request(ownerToken, http.MethodGet, "/api/tasks/"+task.ID, nil, http.StatusNotFound, nil)
		if detail.Task.Title != "Created by member's Main" {
			t.Fatalf("new Task: %+v", detail)
		}
	}

	for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "fixture"}} {
		old := create("Delivery with old " + resource.kind + " grant")
		controlRelease := make(chan struct{})
		obsolete := "obsolete-" + resource.kind
		offered := queue("task_post", obsolete, tasktools.TaskPostArgs{ID: old.Id, Content: obsolete}, controlRelease)
		session := start(old)
		waitOffered("task_post", offered)
		pending, err := control.ListPendingSubmissions(ctx, session)
		if err != nil || len(pending) != 1 || !pending[0].AdmittedAt.Valid {
			t.Fatalf("expected one admitted %s receipt: %+v, %v", resource.kind, pending, err)
		}
		watch := watchSessionPath(t, srv, sessionPath(session)+"/events", memberToken)
		func() {
			defer watch.cancel()
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			q := sqlc.New(tx)
			if err := q.LockTaskWriter(ctx); err != nil {
				t.Fatal(err)
			}
			close(controlRelease)
			watch.until(t, "obsolete Task tool reached the writer", func(tr *transcript) bool {
				return slices.ContainsFunc(tr.items, func(it item) bool {
					return it.Kind == "tool" && it.ID == obsolete && it.Status == "running" && it.EntryID > 0
				})
			})
			now := time.Now().UnixMilli()
			count, err := q.RevokeResource(ctx, sqlc.RevokeResourceParams{ActorID: "owner", UserID: member.ID, Kind: resource.kind, ResourceID: resource.id, Now: sql.NullInt64{Int64: now, Valid: true}})
			if err != nil || count != 1 {
				t.Fatalf("revoke %s: %d rows, %v", resource.kind, count, err)
			}
			count, err = q.GrantResource(ctx, sqlc.GrantResourceParams{ActorID: "owner", UserID: member.ID, Kind: resource.kind, ResourceID: resource.id, Now: now})
			if err != nil || count != 1 {
				t.Fatalf("grant %s: %d rows, %v", resource.kind, count, err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}()
		if result := waitTool(memberToken, session, obsolete); result.Status != "error" || !strings.Contains(result.Output, account.ErrDenied.Error()) {
			t.Fatalf("obsolete %s tool: %+v", resource.kind, result)
		}
		obsoleteReceipt := waitReceipt(old.Id, session)
		if obsoleteReceipt.ID != pending[0].ID || obsoleteReceipt.Status != "unanswered" || obsoleteReceipt.Answer.Valid || obsoleteReceipt.Reason.String != account.ErrDenied.Error() {
			t.Fatalf("obsolete %s receipt: %+v", resource.kind, obsoleteReceipt)
		}
		var operations int
		if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM operations WHERE source_request_id = ?", obsoleteReceipt.ID).Scan(&operations); err != nil || operations != 0 {
			t.Fatalf("obsolete %s receipt stored %d operations: %v", resource.kind, operations, err)
		}
		fresh := create("Delivery with current " + resource.kind + " grant")
		note := "fresh-" + resource.kind
		offered = queue("task_post", note, tasktools.TaskPostArgs{ID: fresh.Id, Content: note}, nil)
		freshSession := start(fresh)
		waitOffered("task_post", offered)
		if result := waitTool(memberToken, freshSession, note); result.Status != "done" {
			t.Fatalf("fresh %s tool: %+v", resource.kind, result)
		}
		if result := waitReceipt(fresh.Id, freshSession); result.Status != "done" || !result.Answer.Valid {
			t.Fatalf("fresh %s receipt: %+v", resource.kind, result)
		}
		if !slices.ContainsFunc(getTask(fresh).Entries, func(e api.TaskEntry) bool { return e.Content == note }) ||
			slices.ContainsFunc(getTask(old).Entries, func(e api.TaskEntry) bool { return e.Content == obsolete }) {
			t.Fatalf("unexpected Timeline after %s grant replacement", resource.kind)
		}
	}
	// Stop the worker to retain a queued receipt across the grant change and restart.
	for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "fixture"}} {
		card := create("Queued before the " + resource.kind + " grant changes")
		closeApp()
		tasks := tasksvc.New(conn, nil).ForUser(member.ID)
		tasks.SetDeliveryAuthorization(account.PinTaskDelivery)
		row, err := tasks.UpdateTask(ctx, card.Key, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)})
		if err != nil || !row.Task.ResponsibleSessionID.Valid {
			t.Fatalf("durable queue: %+v, %v", row, err)
		}
		sid := row.Task.ResponsibleSessionID.Int64
		pending, err := control.ListPendingSubmissions(ctx, sid)
		if err != nil || len(pending) != 1 || pending[0].AdmittedAt.Valid {
			t.Fatalf("expected one unadmitted receipt for %s: %+v, %v", resource.kind, pending, err)
		}
		grant := account.Grant{Actor: "owner", User: member.ID, Kind: resource.kind, ID: resource.id}
		if err := grant.Set(ctx, conn, false); err != nil {
			t.Fatal(err)
		}
		if err := grant.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
		open()
		denied := waitReceipt(card.Id, sid)
		if denied.ID != pending[0].ID || denied.Status != "unanswered" || denied.Reason.String != account.ErrDenied.Error() || denied.Answer.Valid {
			t.Fatalf("queued %s receipt after restart: %+v", resource.kind, denied)
		}
		stored, err := control.GetSubmission(ctx, denied.ID)
		if err != nil || stored.AdmittedAt.Valid {
			t.Fatalf("queued %s receipt reached native admission: %+v, %v", resource.kind, stored, err)
		}
	}

}
