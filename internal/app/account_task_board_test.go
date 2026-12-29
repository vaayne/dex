package app_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	tasksvc "github.com/vaayne/dex/internal/task"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func TestUserStartsPrivateTaskFromAccountBoard(t *testing.T) {
	testAccountTaskBoard(t, "board")
}

func TestUserManagesPrivateArtifactsAndMonitors(t *testing.T) {
	testAccountTaskBoard(t, "artifacts")
}

func TestUserReviewsPrivateTaskEvidence(t *testing.T) {
	testAccountTaskBoard(t, "review")
}

func testAccountTaskBoard(t *testing.T, scenario string) {
	t.Helper()
	t.Parallel()
	// Given an owner and a member who share a Bot and a Provider.
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	dir := t.TempDir()
	ownerToken, err := installationTokenForTest(ctx, dir)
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
		fail     bool
		model    string
		provider string
		searched bool
	}
	const modelWake = "Check model admission"
	calls := make(chan toolCall, 1)
	var pendingMu sync.Mutex
	var pendingSearch *toolCall
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string         `json:"role"`
				Content jsontext.Value `json:"content"`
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
		last := input.Messages[len(input.Messages)-1]
		var call toolCall
		resumedSearch := false
		if last.Role == "tool" {
			pendingMu.Lock()
			if pendingSearch != nil {
				call = *pendingSearch
				pendingSearch = nil
				resumedSearch = true
			}
			pendingMu.Unlock()
		}
		if !resumedSearch && (last.Role == "tool" || bytes.Contains(last.Content, []byte("System wake for Task ")) && !bytes.Contains(last.Content, []byte(modelWake))) {
			_, _ = fmt.Fprintf(w, `data: {"id":"board-turn","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"Tool complete"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", input.Model)
			return
		}
		if !resumedSearch {
			select {
			case call = <-calls:
			default:
				t.Error("unexpected model request without a queued Task tool call")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		if call.fail {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":{"message":"The local model rejected the first request"}}`)
			return
		}
		registered := false
		hasToolSearch := false
		for _, tool := range input.Tools {
			registered = registered || tool.Function.Name == call.name
			hasToolSearch = hasToolSearch || tool.Function.Name == "tool_search"
		}
		if !registered && hasToolSearch && !call.searched {
			call.searched = true
			pendingMu.Lock()
			pendingSearch = &call
			pendingMu.Unlock()
			searchArgs, _ := json.Marshal(map[string]string{"query": call.name})
			_, _ = fmt.Fprintf(w, `data: {"id":"board-turn","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"tool_search","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", input.Model, call.id+"-search", searchArgs)
			return
		}
		call.offered <- registered && (call.model == "" || call.model == input.Model) &&
			(call.provider == "" || r.Header.Get("Authorization") == "Bearer "+call.provider)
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
		_, _ = fmt.Fprintf(w, `data: {"id":"board-turn","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", input.Model, call.id, call.name, args)
	}))
	t.Cleanup(model.Close)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at,shareable)
		    VALUES ('coder','Coder','fixture','test','owner',1,1);
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable)
		    VALUES ('fixture','Fixture','openai-completions','test,alternate',?,'fixture',1,1),
                   ('fixture-b','Second fixture','openai-completions','test',?,'fixture-b',2,1);
	`, model.URL, model.URL); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{member.ID, other.ID} {
		for kind, id := range map[string]string{"bot": "coder", "provider": "fixture"} {
			if err := (account.Grant{Actor: "owner", User: user, Kind: kind, ID: id}).Set(ctx, conn, true); err != nil {
				t.Fatal(err)
			}
		}
	}

	const legacyContent = "private historical Artifact"
	if scenario != "board" {
		legacyDir := filepath.Join(dir, "users", member.ID, "agents", "coder", "artifacts")
		if err := os.MkdirAll(legacyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(legacyDir, "previous.txt"), []byte(legacyContent), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	config := app.Config{DataDir: dir, Home: t.TempDir(), AccountProviderTransport: model.Client().Transport}
	if scenario == "review" {
		config.AutomationCheck = 100 * time.Millisecond
	}
	if err := (account.Grant{Actor: "owner", User: member.ID, Kind: "provider", ID: "fixture-b"}).Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}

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
	request := func(token, method, path string, input any, want int, output any, revision ...int64) []byte {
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
		if len(revision) != 0 {
			r.Header.Set("If-Match", fmt.Sprint(revision[0]))
		}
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
				if row.Kind == "tool" && row.ID == callID && row.EntryID > 0 && (row.Output != "" || row.Truncated) {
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

	if scenario == "board" {
		const sessionTitle = "Member-only Work session"
		const attentionReason = "member-only-attention-reason"
		if _, err := conn.ExecContext(ctx, "UPDATE tasks SET attention_reason = ? WHERE id = ?", attentionReason, card.Id); err != nil {
			t.Fatal(err)
		}
		var workSession api.Session
		request(memberToken, http.MethodPost, botPath+"/sessions", nil, http.StatusCreated, &workSession)
		if _, err := conn.ExecContext(ctx, "UPDATE sessions SET title = ? WHERE id = ?", sessionTitle, workSession.Id); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `
          INSERT INTO submissions(id,session_id,user_id,content,source_key,origin,source,status,created_at,settled_at,answer)
          VALUES ('work-test',?,?,'Read my work','work-test','web','user','done',1,2,'Member-only answer')
        `, workSession.Id, member.ID); err != nil {
			t.Fatal(err)
		}
		seen := []api.WorkUnread{{BotId: "coder", Id: workSession.Id, SeenAt: 2}}
		for _, user := range []string{ownerToken, otherToken} {
			for _, query := range []string{"/api/work/sessions?botId=coder&unreadOnly=true", "/api/work/sessions?botId=coder"} {
				foreign := request(user, http.MethodGet, query, nil, http.StatusOK, nil)
				if bytes.Contains(foreign, []byte(privateTitle)) || bytes.Contains(foreign, []byte(sessionTitle)) || bytes.Contains(foreign, []byte(attentionReason)) {
					t.Fatalf("Work (%s) disclosed another account's Task, Session, or attentionReason", query)
				}
			}
			request(user, http.MethodPost, "/api/work/seen", seen, http.StatusNoContent, nil)
		}
		var page api.WorkPage
		body := request(memberToken, http.MethodGet, "/api/work/sessions", nil, http.StatusOK, &page)
		if !bytes.Contains(body, []byte(privateTitle)) || !bytes.Contains(body, []byte(sessionTitle)) || !slices.Contains(page.Unread, seen[0]) {
			t.Fatal("Member's Work omitted their Task or an unread Session")
		}
		foundProjection := false
		for _, branches := range [][]api.WorkBranch{page.Needs, page.Pinned, page.Active, page.Recent} {
			for _, branch := range branches {
				if branch.Root.Task != nil && branch.Root.Task.Title == privateTitle {
					if branch.Root.Task.WorkState == nil || *branch.Root.Task.WorkState != api.TaskWorkStateNeedsAttention {
						t.Fatalf("Member's Work task workState = %v, want %q", branch.Root.Task.WorkState, api.TaskWorkStateNeedsAttention)
					}
					if branch.Root.Task.AttentionReason == nil || *branch.Root.Task.AttentionReason != attentionReason {
						t.Fatalf("Member's Work task attentionReason = %v, want %q", branch.Root.Task.AttentionReason, attentionReason)
					}
					foundProjection = true
				}
			}
		}
		if !foundProjection {
			t.Fatal("Member's Work omitted task projection for private task")
		}
		request(memberToken, http.MethodPost, "/api/work/seen", seen, http.StatusNoContent, nil)
		request(memberToken, http.MethodGet, "/api/work/sessions?botId=coder", nil, http.StatusOK, &page)
		if slices.Contains(page.Unread, seen[0]) {
			t.Fatal("Member could not mark their Work session seen")
		}
	}

	if scenario != "board" {
		const artifactContent = "private document from the member"
		upload := func(token, content string) engine.Attachment {
			t.Helper()
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("file", "document.txt")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(part, content); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+botPath+"/uploads", &body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			var a engine.Attachment
			if err != nil || res.StatusCode != http.StatusCreated {
				t.Fatalf("upload: %d %s, %v", res.StatusCode, data, err)
			}
			if err := json.Unmarshal(data, &a); err != nil || a.Path == "" {
				t.Fatalf("upload locator: %s, %v", data, err)
			}
			return a
		}
		file := upload(memberToken, artifactContent)
		readPublished := func(result engine.Item) artifact.Published {
			t.Helper()
			var out artifact.Published
			if err := json.Unmarshal([]byte(result.Output), &out); err != nil || result.Status != "done" || out.ID == "" {
				t.Fatalf("artifact_publish: %+v, %v", result, err)
			}
			return out
		}
		published := readPublished(runMain(memberToken, memberMain.Id, "artifact_publish", session.ArtifactPublishArgs{Path: file.Path}))
		if result := runMain(memberToken, memberMain.Id, "artifact_publish", session.ArtifactPublishArgs{Path: "unuploaded-fixture.txt"}); result.Status != "error" {
			t.Fatalf("artifact_publish outside uploads: %+v", result)
		}
		getArgs := session.ArtifactGetArgs{ID: published.ID, Version: 1}
		result := runMain(memberToken, memberMain.Id, "artifact_get", getArgs)
		var copied session.ArtifactGetResult
		if err := json.Unmarshal([]byte(result.Output), &copied); err != nil || result.Status != "done" || copied.ID != published.ID || copied.Path == file.Path {
			t.Fatalf("artifact_get: %+v, %v", result, err)
		}
		copyID := strings.Split(copied.Path, "/")
		if len(copyID) != 3 || string(request(memberToken, http.MethodGet, botPath+"/uploads/"+copyID[1], nil, http.StatusOK, nil)) != artifactContent {
			t.Fatalf("copied Artifact upload: %+v", copied)
		}

		artifactPath := "/api/artifacts/" + published.ID
		legacyPath := botPath + "/artifacts/previous.txt"
		var renamed api.Artifact
		request(memberToken, http.MethodPatch, artifactPath, map[string]string{"name": "Member document"}, http.StatusOK, &renamed)
		if renamed.Name != "Member document" || renamed.SessionId != memberMain.Id || renamed.BotId != "coder" {
			t.Fatalf("renamed Artifact: %+v", renamed)
		}
		var listed struct {
			Artifacts []api.Artifact `json:"artifacts"`
		}
		request(memberToken, http.MethodGet, "/api/artifacts", nil, http.StatusOK, &listed)
		if len(listed.Artifacts) != 2 || !slices.ContainsFunc(listed.Artifacts, func(a api.Artifact) bool {
			return a.Id == published.ID && a.Name == renamed.Name && a.SessionId == memberMain.Id
		}) {
			t.Fatalf("member's Artifact list: %+v", listed)
		}
		if got := request(memberToken, http.MethodGet, legacyPath, nil, http.StatusOK, nil); string(got) != legacyContent {
			t.Fatalf("legacy Artifact content: %q", got)
		}
		for _, user := range []struct {
			token string
			main  int64
		}{{ownerToken, ownerMain.Id}, {otherToken, otherMain.Id}} {
			for _, path := range []string{legacyPath, artifactPath + "/versions", published.URL} {
				request(user.token, http.MethodGet, path, nil, http.StatusNotFound, nil)
			}
			request(user.token, http.MethodPatch, artifactPath, map[string]string{"name": "Foreign rename"}, http.StatusNotFound, nil)
			request(user.token, http.MethodDelete, artifactPath, nil, http.StatusNotFound, nil)
			if data := request(user.token, http.MethodGet, "/api/artifacts", nil, http.StatusOK, nil); bytes.Contains(data, []byte(published.ID)) ||
				bytes.Contains(data, []byte("previous.txt")) {
				t.Fatalf("foreign Artifact list: %s", data)
			}
			if got := runMain(user.token, user.main, "artifact_list", session.ArtifactListArgs{}); got.Status != "done" || got.Output != "[]" {
				t.Fatalf("foreign Artifact tool list: %+v", got)
			}
			if got := runMain(user.token, user.main, "artifact_get", getArgs); got.Status != "error" || strings.Contains(got.Output, artifactContent) {
				t.Fatalf("foreign Artifact tool get: %+v", got)
			}
			foreign := upload(user.token, "foreign document")
			if got := runMain(user.token, user.main, "artifact_publish", session.ArtifactPublishArgs{Path: foreign.Path, ArtifactID: published.ID}); got.Status != "error" {
				t.Fatalf("foreign Artifact tool publish: %+v", got)
			}
		}

		artifactTask := create("Publish an Artifact from a Task delivery")
		offered := queue("artifact_publish", "delivery-artifact", session.ArtifactPublishArgs{Path: copied.Path, ArtifactID: published.ID}, nil)
		artifactDelivery := start(artifactTask)
		waitOffered("artifact_publish", offered)
		fromTask := readPublished(waitTool(memberToken, artifactDelivery, "delivery-artifact"))
		if fromTask.ID != published.ID || fromTask.Version != 2 || string(request(memberToken, http.MethodGet, fromTask.URL, nil, http.StatusOK, nil)) != artifactContent {
			t.Fatalf("Task Artifact version: %+v", fromTask)
		}
		if receipt := waitReceipt(artifactTask.Id, artifactDelivery); receipt.Status != "done" {
			t.Fatalf("Artifact Task delivery: %+v", receipt)
		}
		if scenario == "review" {
			const privateSummary = "Member-only delivery evidence"
			privateReview := api.TaskReview{
				Type: "plan", Summary: privateSummary, Gap: "Plan needs approval", Next: "Review",
				Items: []tasksvc.ReviewItem{
					{Number: 1, Change: "Record the first version", Sample: "Report", After: "Recorded", AfterURL: published.URL},
					{Number: 2, Change: "Verify the revised report", Sample: "Report", After: "Verified", BeforeURL: published.URL, AfterURL: fromTask.URL},
				},
			}
			ownerFile := upload(ownerToken, "owner-only evidence")
			ownerVersion := readPublished(runMain(ownerToken, ownerMain.Id, "artifact_publish", session.ArtifactPublishArgs{Path: ownerFile.Path}))
			badReview := privateReview
			badReview.Items = []tasksvc.ReviewItem{{Number: 1, Change: "Read a report", Sample: "Report", After: "Read", AfterURL: ownerVersion.URL}}
			foreignEvidence := create("Reject evidence from another account")
			offered := queue("task_post", "foreign-evidence", tasktools.TaskPostArgs{ID: foreignEvidence.Id, Content: "Proposed plan", Review: &badReview}, nil)
			foreignDelivery := start(foreignEvidence)
			waitOffered("task_post", offered)
			if got := waitTool(memberToken, foreignDelivery, "foreign-evidence"); got.Status != "error" {
				t.Fatalf("foreign Artifact accepted as Task evidence: %+v", got)
			}
			if got := getTask(foreignEvidence).Task.Review; got != nil {
				t.Fatalf("foreign evidence saved: %+v", got)
			}

			reviewTask := create("Review private versions")
			taskPath := "/api/tasks/" + reviewTask.Key
			offered = queue("task_post", "post-plan", tasktools.TaskPostArgs{ID: reviewTask.Id, Content: "Review the proposed plan", Review: &privateReview}, nil)
			reviewDelivery := start(reviewTask)
			waitOffered("task_post", offered)
			if got := waitTool(memberToken, reviewDelivery, "post-plan"); got.Status != "done" {
				t.Fatalf("private plan rejected: %+v", got)
			}
			waitReceipt(reviewTask.Id, reviewDelivery)
			plan := getTask(reviewTask).Task
			if plan.Review == nil || plan.ReviewEntryId == nil || plan.Review.Summary != privateSummary ||
				len(plan.Review.Items) != 2 || plan.Review.Items[1].AfterURL != fromTask.URL {
				t.Fatalf("missing private versioned plan: %+v", plan)
			}
			if body := request(memberToken, http.MethodGet, "/api/tasks", nil, http.StatusOK, nil); !bytes.Contains(body, []byte(privateSummary)) {
				t.Fatalf("member's Task list did not contain the review: %s", body)
			}
			feedback := api.TaskEntryCreate{ReviewEntryId: plan.ReviewEntryId, Items: new([]api.TaskFeedbackItem{
				{Number: 1, Action: "agree"},
				{Number: 2, Action: "defer", Text: "Check the updated report", Owner: "Member", Resume: "When checks pass"},
			})}
			for _, user := range []struct {
				token string
				main  int64
			}{{ownerToken, ownerMain.Id}, {otherToken, otherMain.Id}} {
				if body := request(user.token, http.MethodGet, "/api/tasks", nil, http.StatusOK, nil); bytes.Contains(body, []byte(privateSummary)) {
					t.Fatalf("foreign Task list disclosed evidence: %s", body)
				}
				if body := request(user.token, http.MethodGet, taskPath, nil, http.StatusNotFound, nil); bytes.Contains(body, []byte(privateSummary)) {
					t.Fatalf("foreign Task response disclosed evidence: %s", body)
				}
				request(user.token, http.MethodPost, taskPath+"/entries", feedback, http.StatusNotFound, nil, plan.Revision)
				if got := runMain(user.token, user.main, "task_read", tasktools.TaskReadArgs{ID: reviewTask.Id}); got.Status != "error" || strings.Contains(got.Output, privateSummary) {
					t.Fatalf("foreign task_read disclosed evidence: %+v", got)
				}
				if got := runMain(user.token, user.main, "task_post", tasktools.TaskPostArgs{ID: reviewTask.Id, Content: "Foreign plan", Review: &privateReview}); got.Status != "error" {
					t.Fatalf("foreign task_post submitted a review: %+v", got)
				}
				if got := runMain(user.token, user.main, "task_update", tasktools.TaskUpdateArgs{ID: reviewTask.Id, Status: "in_review", Review: &privateReview}); got.Status != "error" {
					t.Fatalf("foreign task_update submitted a review: %+v", got)
				}
			}
			if got := runMain(memberToken, memberMain.Id, "task_read", tasktools.TaskReadArgs{ID: reviewTask.Id}); got.Status != "done" || !strings.Contains(got.Output, privateSummary) {
				t.Fatalf("member task_read did not contain the review: %+v", got)
			}
			offered = queue("ask_user", "ask-plan", session.AskUserArgs{PlanEntryID: *plan.ReviewEntryId, Question: "Proceed with this evidence?", Options: []string{"Yes", "No"}}, nil)
			var posted api.TaskEntry
			request(memberToken, http.MethodPost, taskPath+"/entries", feedback, http.StatusCreated, &posted, plan.Revision)
			if posted.ReviewEntryId == nil || *posted.ReviewEntryId != *plan.ReviewEntryId || posted.Items == nil || len(*posted.Items) != 2 {
				t.Fatalf("review feedback was not stored in one entry: %+v", posted)
			}
			waitOffered("ask_user", offered)
			if got := waitTool(memberToken, reviewDelivery, "ask-plan"); got.Status != "done" {
				t.Fatalf("private plan question: %+v", got)
			}
			waitReceipt(reviewTask.Id, reviewDelivery)
			detail := getTask(reviewTask)
			if len(detail.Questions) != 1 || detail.Questions[0].SessionId != reviewDelivery {
				t.Fatalf("plan question was not bound to the private delivery: %+v", detail.Questions)
			}
			request(memberToken, http.MethodPost, taskPath+"/entries", feedback, http.StatusPreconditionFailed, nil, plan.Revision)
			mainRelease := make(chan struct{})
			releaseMain := sync.OnceFunc(func() { close(mainRelease) })
			defer releaseMain()
			mainCall := queue("task_read", "main-before-review", tasktools.TaskReadArgs{ID: reviewTask.Id}, mainRelease)
			request(memberToken, http.MethodPost, sessionPath(memberMain.Id)+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Read this Task while I review it"}, http.StatusAccepted, nil)
			waitOffered("task_read before review feedback", mainCall)
			deliveryReview := privateReview
			deliveryReview.Type = "delivery"
			deliveryReview.Gap = "No remaining gaps"
			offered = queue("task_update", "submit-review", tasktools.TaskUpdateArgs{ID: reviewTask.Id, Status: "in_review", Result: "Verified both versions", Review: &deliveryReview}, nil)
			answer := api.TaskEntryCreate{AnswersQuestionId: new(detail.Questions[0].Id), Content: new("Yes")}
			request(memberToken, http.MethodPost, taskPath+"/entries", answer, http.StatusCreated, nil, detail.Task.Revision)
			waitOffered("task_update", offered)
			if got := waitTool(memberToken, reviewDelivery, "submit-review"); got.Status != "done" {
				t.Fatalf("private delivery review: %+v", got)
			}
			decision := getTask(reviewTask)
			if decision.Task.Status != "in_review" || decision.Task.Review == nil || decision.Task.ReviewEntryId == nil ||
				decision.Task.Review.PlanEntryID != *plan.ReviewEntryId || decision.Task.Review.PreviousEntryID != 0 ||
				!slices.ContainsFunc(decision.Entries, func(item api.TaskEntry) bool {
					return item.Id == posted.Id && item.Items != nil && len(*item.Items) == 2
				}) {
				t.Fatalf("private review history: %+v", decision)
			}
			waitReceipt(reviewTask.Id, reviewDelivery)
			// A waiting Main wake must not block a Web turn or join it under the
			// wrong model grant.
			var pendingWake string
			if err := conn.QueryRowContext(ctx, `SELECT id FROM submissions
				WHERE source = 'wake' AND id LIKE ? AND status = 'pending' AND admitted_at IS NULL`,
				"task-attention:"+reviewTask.Id+":%:review:%").Scan(&pendingWake); err != nil {
				t.Fatalf("read deferred Main wake: %v", err)
			}
			anotherMain := queue("task_read", "main-after-review", tasktools.TaskReadArgs{ID: reviewTask.Id}, nil)
			request(memberToken, http.MethodPost, sessionPath(memberMain.Id)+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Read the updated Task"}, http.StatusAccepted, nil)
			releaseMain()
			waitOffered("task_read after review feedback", anotherMain)
			if got := waitTool(memberToken, memberMain.Id, "main-after-review"); got.Status != "done" {
				t.Fatalf("Web turn after deferred Main wake: %+v", got)
			}
			wakeCtx, cancelWake := context.WithTimeout(ctx, 10*time.Second)
			defer cancelWake()
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				var rows, settled int
				var state string
				err := conn.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(status = 'done' AND user_id = ? AND session_id = ?), 0),
					coalesce(group_concat(status || ':' || coalesce(reason, '') || ':' || session_id ||
						':marked=' || (source_key IS NOT NULL) || ':admitted=' || (admitted_at IS NOT NULL)), '')
					FROM submissions WHERE source = 'wake' AND id LIKE ?`, member.ID, memberMain.Id, "task-attention:"+reviewTask.Id+":%:review:%").Scan(&rows, &settled, &state)
				if err != nil {
					t.Fatalf("private review Main wake: %v", err)
				}
				if rows == 1 && settled == 1 {
					break
				}
				if rows > 1 || rows == 1 && strings.HasPrefix(state, "unanswered:") {
					t.Fatalf("private review Main wake for session %d: rows=%d, delivered=%d, state=%q", memberMain.Id, rows, settled, state)
				}
				select {
				case <-wakeCtx.Done():
					t.Fatalf("private review Main wake for session %d: rows=%d, delivered=%d, state=%q", memberMain.Id, rows, settled, state)
				case <-tick.C:
				}
			}
			taskRow, err := control.GetUserTask(ctx, sqlc.GetUserTaskParams{ID: reviewTask.Id, UserID: member.ID})
			if err != nil {
				t.Fatal(err)
			}
			prefix := tasksvc.AttentionWakePrefix(taskRow.ID, taskRow.Generation)
			questionWake := prefix + "question:" + detail.Questions[0].Id
			insertWake := func(id string, main int64, accountMode int64) {
				t.Helper()
				rows, err := control.CreateMainAttentionWake(ctx, sqlc.CreateMainAttentionWakeParams{
					ID: id, SessionID: main, Content: "System wake for Task " + reviewTask.Id,
					CreatedAt: time.Now().UnixMilli(), TaskID: taskRow.ID, Generation: taskRow.Generation, Account: accountMode,
				})
				if err != nil || rows != 1 {
					t.Fatalf("persist wake %s: %d rows, %v", id, rows, err)
				}
			}
			checkWake := func(id string, want string) {
				t.Helper()
				wakeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				tick := time.NewTicker(20 * time.Millisecond)
				defer tick.Stop()
				for {
					row, err := control.GetSubmission(wakeCtx, id)
					if err != nil {
						t.Fatalf("read wake %s: %v", id, err)
					}
					if row.Status != "pending" {
						if row.Status != want || (want == "unanswered" && (row.Answer.Valid || row.Reason.String != account.ErrDenied.Error() || row.AdmittedAt.Valid)) {
							t.Fatalf("wake %s: %+v", id, row)
						}
						return
					}
					select {
					case <-wakeCtx.Done():
						t.Fatalf("wake %s remained pending", id)
					case <-tick.C:
					}
				}
			}
			closeApp()
			insertWake(prefix+"stopped:restart", memberMain.Id, 1)
			insertWake(prefix+"stopped:legacy", memberMain.Id, 0)
			insertWake(prefix+"stopped:foreign", otherMain.Id, 0)
			oldGeneration := tasksvc.AttentionWakePrefix(taskRow.ID, taskRow.Generation-1) + "stopped:old-generation"
			insertWake(oldGeneration, memberMain.Id, 1)
			if _, err := conn.ExecContext(ctx, "UPDATE submissions SET source_key = id WHERE id = ?", prefix+"stopped:foreign"); err != nil {
				t.Fatal(err)
			}
			open()
			checkWake(prefix+"stopped:restart", "done")
			checkWake(prefix+"stopped:legacy", "unanswered")
			checkWake(prefix+"stopped:foreign", "unanswered")
			checkWake(oldGeneration, "unanswered")
			checkWake(questionWake, "done")
			for _, selection := range []struct{ provider, model string }{
				{"fixture", "alternate"}, {"fixture-b", "test"}, {"fixture", "test"},
			} {
				mainPath := sessionPath(memberMain.Id)
				label := selection.provider + "-" + selection.model
				same := selection.provider == "fixture" && selection.model == "test"
				request(memberToken, http.MethodPut, mainPath+"/settings", map[string]string{"provider": selection.provider, "modelId": selection.model}, http.StatusOK, nil)
				closeApp()
				id := prefix + "stopped:model-" + label
				insertWake(id, memberMain.Id, 1)
				if _, err := conn.ExecContext(ctx, "UPDATE submissions SET content = ? WHERE id = ?", modelWake, id); err != nil {
					t.Fatal(err)
				}
				release := make(chan struct{})
				releaseWake := sync.OnceFunc(func() { close(release) })
				defer releaseWake()
				offered := make(chan bool, 1)
				args := tasktools.TaskReadArgs{ID: reviewTask.Id}
				calls <- toolCall{name: "task_read", id: "wake-" + label, args: args, offered: offered, release: release, model: "test", provider: "fixture"}
				open()
				waitOffered("task_read on the pinned model", offered)
				message := api.MessageInput{Id: uuid.NewV7().String(), Text: "Read this Task from Web"}
				compact := map[string]string{"id": uuid.NewV7().String()}
				continuation := map[string]string{"id": uuid.NewV7().String()}
				request(memberToken, http.MethodPost, mainPath+"/continue", continuation, http.StatusConflict, nil)
				if same {
					request(memberToken, http.MethodPost, mainPath+"/compact", compact, http.StatusAccepted, nil)
				} else {
					request(memberToken, http.MethodPost, mainPath+"/messages", message, http.StatusConflict, nil)
					request(memberToken, http.MethodPost, mainPath+"/compact", compact, http.StatusConflict, nil)
				}
				calls <- toolCall{name: "task_read", id: "web-" + label, args: args, offered: offered, model: selection.model, provider: selection.provider}
				if same {
					request(memberToken, http.MethodPost, mainPath+"/messages", message, http.StatusAccepted, nil)
				}
				releaseWake()
				checkWake(id, "done")
				if !same {
					request(memberToken, http.MethodPost, mainPath+"/messages", message, http.StatusAccepted, nil)
				}
				waitOffered("task_read on the Web model", offered)
				if got := waitTool(memberToken, memberMain.Id, "web-"+label); got.Status != "done" {
					t.Fatalf("Web tool on %s: %+v", label, got)
				}
			}
			if _, err := conn.ExecContext(ctx, "UPDATE tasks SET attention_reason = '', next_check_at = 1 WHERE id = ? AND user_id = ?", foreignEvidence.Id, member.ID); err != nil {
				t.Fatal(err)
			}
			dueCtx, cancelDue := context.WithTimeout(ctx, 10*time.Second)
			defer cancelDue()
			dueTick := time.NewTicker(20 * time.Millisecond)
			defer dueTick.Stop()
			for {
				var reason string
				err := conn.QueryRowContext(dueCtx, "SELECT attention_reason FROM tasks WHERE id = ? AND user_id = ?", foreignEvidence.Id, member.ID).Scan(&reason)
				if err != nil {
					t.Fatalf("reconcile overdue Task: %v", err)
				}
				if reason == "stopped" {
					break
				}
				select {
				case <-dueCtx.Done():
					t.Fatalf("scheduler did not reconcile the overdue Task: %q", reason)
				case <-dueTick.C:
				}
			}
			feedback.ReviewEntryId = decision.Task.ReviewEntryId
			for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "fixture"}} {
				grant := account.Grant{Actor: "owner", User: member.ID, Kind: resource.kind, ID: resource.id}
				if err := grant.Set(ctx, conn, false); err != nil {
					t.Fatal(err)
				}
				request(memberToken, http.MethodPost, taskPath+"/entries", feedback, http.StatusForbidden, nil, decision.Task.Revision)
				if history := getTask(reviewTask); history.Task.Revision != decision.Task.Revision || len(history.Entries) != len(decision.Entries) {
					t.Fatalf("revoked %s changed the private review history: %+v", resource.kind, history)
				}
				closeApp()
				oldWake := prefix + "stopped:revoked-" + resource.kind
				insertWake(oldWake, memberMain.Id, 1)
				if err := grant.Set(ctx, conn, true); err != nil {
					t.Fatal(err)
				}
				open()
				checkWake(oldWake, "unanswered")
			}
			return
		}
		monitorPath := sessionPath(artifactDelivery) + "/monitors"
		waitRequest := api.MonitorCreate{TaskId: artifactTask.Id, Wait: true, Prompt: "Private member wait"}
		createWait := func() api.Monitor {
			t.Helper()
			var monitor api.Monitor
			request(memberToken, http.MethodPost, monitorPath, waitRequest, http.StatusCreated, &monitor)
			return monitor
		}
		monitor := createWait()
		monitorURL := monitorPath + "/" + monitor.Id
		var monitors api.MonitorList
		request(memberToken, http.MethodGet, monitorPath, nil, http.StatusOK, &monitors)
		if len(monitors.Monitors) != 1 || monitors.Monitors[0].Id != monitor.Id {
			t.Fatalf("member's Monitors: %+v", monitors)
		}
		resume := api.MonitorUpdate{Action: "resume"}
		for _, token := range []string{ownerToken, otherToken} {
			request(token, http.MethodGet, monitorPath, nil, http.StatusNotFound, nil)
			request(token, http.MethodPost, monitorPath, waitRequest, http.StatusNotFound, nil)
			request(token, http.MethodGet, monitorURL, nil, http.StatusNotFound, nil)
			request(token, http.MethodPatch, monitorURL, resume, http.StatusNotFound, nil)
			request(token, http.MethodDelete, monitorURL, nil, http.StatusNotFound, nil)
		}
		foreignSessionURL := sessionPath(memberMain.Id) + "/monitors/" + monitor.Id
		request(memberToken, http.MethodGet, foreignSessionURL, nil, http.StatusNotFound, nil)
		request(memberToken, http.MethodPatch, foreignSessionURL, resume, http.StatusNotFound, nil)
		request(memberToken, http.MethodDelete, foreignSessionURL, nil, http.StatusNotFound, nil)
		request(memberToken, http.MethodGet, monitorURL, nil, http.StatusNotFound, nil) // A quiet wait has no command detail.
		request(memberToken, http.MethodPatch, monitorURL, api.MonitorUpdate{Action: "check"}, http.StatusForbidden, nil)
		request(memberToken, http.MethodPatch, monitorURL, api.MonitorUpdate{Action: "frequency", IntervalSeconds: new(60)}, http.StatusForbidden, nil)
		resumed := queue("task_read", "monitor-resumed-delivery", tasktools.TaskReadArgs{ID: artifactTask.Id}, nil)
		request(memberToken, http.MethodPatch, monitorURL, resume, http.StatusOK, nil)
		waitOffered("task_read", resumed)
		if got := waitTool(memberToken, artifactDelivery, "monitor-resumed-delivery"); got.Status != "done" {
			t.Fatalf("Monitor did not resume the Task delivery: %+v", got)
		}
		resumedReceipt := waitReceipt(artifactTask.Id, artifactDelivery)
		if resumedReceipt.Status != "done" {
			t.Fatalf("Monitor resume receipt: %+v", resumedReceipt)
		}
		stopped := createWait()
		request(memberToken, http.MethodDelete, monitorPath+"/"+stopped.Id, nil, http.StatusOK, nil)
		// The detail route can read a historical check command without enabling its execution.
		historical := createWait()
		const commandText = "recorded check description"
		if _, err := conn.ExecContext(ctx, "UPDATE monitors SET command = ? WHERE id = ?", commandText, strings.TrimPrefix(historical.Id, "schedule-")); err != nil {
			t.Fatal(err)
		}
		historicalURL := monitorPath + "/" + historical.Id
		var command api.MonitorCommand
		request(memberToken, http.MethodGet, historicalURL, nil, http.StatusOK, &command)
		if command.Command != commandText || command.Output != nil {
			t.Fatalf("historical Monitor: %+v", command)
		}
		request(ownerToken, http.MethodGet, historicalURL, nil, http.StatusNotFound, nil)
		request(otherToken, http.MethodGet, historicalURL, nil, http.StatusNotFound, nil)
		request(memberToken, http.MethodPatch, historicalURL, resume, http.StatusForbidden, nil)
		request(memberToken, http.MethodDelete, historicalURL, nil, http.StatusForbidden, nil)
		held := createWait()
		heldURL := monitorPath + "/" + held.Id

		for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "fixture"}} {
			grant := account.Grant{Actor: "owner", User: member.ID, Kind: resource.kind, ID: resource.id}
			if err := grant.Set(ctx, conn, false); err != nil {
				t.Fatal(err)
			}
			if got := request(memberToken, http.MethodGet, published.URL, nil, http.StatusOK, nil); string(got) != artifactContent {
				t.Fatalf("revoked Artifact content: %q", got)
			}
			request(memberToken, http.MethodGet, legacyPath, nil, http.StatusOK, nil)
			request(memberToken, http.MethodGet, artifactPath+"/versions", nil, http.StatusOK, nil)
			request(memberToken, http.MethodPatch, artifactPath, map[string]string{"name": "Revoked rename"}, http.StatusForbidden, nil)
			request(memberToken, http.MethodDelete, artifactPath, nil, http.StatusForbidden, nil)
			request(memberToken, http.MethodPost, monitorPath, waitRequest, http.StatusForbidden, nil)
			request(memberToken, http.MethodPatch, heldURL, resume, http.StatusForbidden, nil)
			request(memberToken, http.MethodDelete, heldURL, nil, http.StatusForbidden, nil)
			if err := grant.Set(ctx, conn, true); err != nil {
				t.Fatal(err)
			}
			old := create("Monitor wake with old " + resource.kind + " grant")
			initial := queue("task_read", "prepare-monitor-"+resource.kind, tasktools.TaskReadArgs{ID: old.Id}, nil)
			deliveryID := start(old)
			waitOffered("task_read", initial)
			if result := waitReceipt(old.Id, deliveryID); result.Status != "done" {
				t.Fatalf("initial receipt before Monitor wake: %+v", result)
			}
			path := sessionPath(deliveryID) + "/monitors"
			var delayed api.Monitor
			request(memberToken, http.MethodPost, path, api.MonitorCreate{TaskId: old.Id, Wait: true, Prompt: "Wait for an Artifact"}, http.StatusCreated, &delayed)
			controlRelease := make(chan struct{})
			obsolete := "obsolete-artifact-" + resource.kind
			offered := queue("artifact_publish", obsolete, session.ArtifactPublishArgs{Path: copied.Path, ArtifactID: published.ID}, controlRelease)
			request(memberToken, http.MethodPatch, path+"/"+delayed.Id, resume, http.StatusOK, nil)
			waitOffered("artifact_publish", offered)
			pending, err := control.ListPendingSubmissions(ctx, deliveryID)
			if err != nil || len(pending) != 1 || !pending[0].AdmittedAt.Valid {
				t.Fatalf("expected one admitted %s receipt: %+v, %v", resource.kind, pending, err)
			}
			watch := watchSessionPath(t, srv, sessionPath(deliveryID)+"/events", memberToken)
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
				watch.until(t, "obsolete tool reached the writer", func(tr *transcript) bool {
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
			if result := waitTool(memberToken, deliveryID, obsolete); result.Status != "error" || !strings.Contains(result.Output, account.ErrDenied.Error()) {
				t.Fatalf("obsolete %s tool: %+v", resource.kind, result)
			}
			obsoleteReceipt := waitReceipt(old.Id, deliveryID)
			if obsoleteReceipt.ID != pending[0].ID || obsoleteReceipt.Status != "unanswered" || obsoleteReceipt.Answer.Valid || obsoleteReceipt.Reason.String != account.ErrDenied.Error() {
				t.Fatalf("obsolete %s receipt: %+v", resource.kind, obsoleteReceipt)
			}
			var operations int
			if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM operations WHERE source_request_id = ?", obsoleteReceipt.ID).Scan(&operations); err != nil || operations != 0 {
				t.Fatalf("obsolete %s receipt stored %d operations: %v", resource.kind, operations, err)
			}
			var versions struct {
				Versions []api.ArtifactVersion `json:"versions"`
			}
			request(memberToken, http.MethodGet, artifactPath+"/versions", nil, http.StatusOK, &versions)
			if len(versions.Versions) != 2 || !slices.ContainsFunc(versions.Versions, func(v api.ArtifactVersion) bool { return v.Version == 2 && v.SessionId == artifactDelivery }) {
				t.Fatalf("obsolete %s grant changed the Artifact: %+v", resource.kind, versions)
			}
		}
		request(memberToken, http.MethodPatch, heldURL, resume, http.StatusForbidden, nil)
		if receipt := waitReceipt(artifactTask.Id, artifactDelivery); receipt.ID != resumedReceipt.ID || receipt.Status != "done" {
			t.Fatalf("late Monitor changed the settled delivery: %+v", receipt)
		}
		freshArtifact := readPublished(runMain(memberToken, memberMain.Id, "artifact_publish", session.ArtifactPublishArgs{Path: file.Path, ArtifactID: published.ID}))
		if freshArtifact.Version != 3 || string(request(memberToken, http.MethodGet, freshArtifact.URL, nil, http.StatusOK, nil)) != artifactContent {
			t.Fatalf("replacement grant could not publish: %+v", freshArtifact)
		}
		request(memberToken, http.MethodDelete, artifactPath, nil, http.StatusOK, nil)
		request(memberToken, http.MethodGet, published.URL, nil, http.StatusNotFound, nil)
		return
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

	// Each Board response contains only the caller's Tasks and Sessions.
	const attention = "/api/board/attention"
	var board api.BoardAttention
	request(memberToken, http.MethodGet, attention, nil, http.StatusOK, &board)
	if board.TaskAttention == nil || !slices.ContainsFunc(*board.TaskAttention, func(item api.BoardAttentionTaskReview) bool {
		return item.Title == privateTitle
	}) {
		t.Fatalf("member's Board does not include the reviewed Task: %+v", board)
	}
	for _, token := range []string{ownerToken, otherToken} {
		body := request(token, http.MethodGet, attention, nil, http.StatusOK, &board)
		if bytes.Contains(body, []byte(privateTitle)) || slices.ContainsFunc(board.Sessions, func(s api.BoardAttentionSession) bool { return s.Id == delivery }) ||
			slices.ContainsFunc(board.Recent, func(s api.BoardRecentSession) bool { return s.Id == delivery }) {
			t.Fatalf("foreign Board disclosed the member's work: %s", body)
		}
	}

	var createdSession api.Session
	request(memberToken, http.MethodPost, botPath+"/sessions", nil, http.StatusCreated, &createdSession)
	const contextSuffix = "/context"
	request(memberToken, http.MethodGet, sessionPath(createdSession.Id)+contextSuffix, nil, http.StatusOK, nil)
	request(memberToken, http.MethodPost, sessionPath(createdSession.Id)+"/seen", nil, http.StatusNoContent, nil)
	for _, token := range []string{ownerToken, otherToken} {
		request(token, http.MethodGet, sessionPath(createdSession.Id)+contextSuffix, nil, http.StatusNotFound, nil)
		request(token, http.MethodPost, sessionPath(createdSession.Id)+"/seen", nil, http.StatusNotFound, nil)
	}

	personal := sessionPath(createdSession.Id)
	const history = "/history?before=9000000000000"
	const privateMessage = "Member keeps this Session private"
	waitHistory := func(id int64, description string, match func(engine.Item) bool) engine.Item {
		t.Helper()
		var result engine.Item
		eventually(t, description, func() (bool, any) {
			var page engine.History
			request(memberToken, http.MethodGet, sessionPath(id)+history, nil, http.StatusOK, &page)
			for _, row := range page.Items {
				if match(row) {
					result = row
					return true, row
				}
			}
			return false, page.Items
		})
		return result
	}
	sendPersonal := func(text string) string {
		t.Helper()
		id := uuid.NewV7().String()
		request(memberToken, http.MethodPost, personal+"/messages", api.MessageInput{Id: id, Text: text}, http.StatusAccepted, nil)
		return id
	}
	// The tool executes from a Session created by the public account route.
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	started := queue("task_list", "personal-task-list", tasktools.TaskListArgs{}, release)
	sendPersonal(privateMessage)
	waitOffered("task_list", started)
	const withdrawnText = "Queued input for withdrawal"
	message := sendPersonal(withdrawnText)
	withdrawPath := personal + "/messages/" + message + "/withdraw"
	for _, token := range []string{ownerToken, otherToken} {
		request(token, http.MethodPost, withdrawPath, nil, http.StatusNotFound, nil)
	}
	for range 2 {
		var withdrawn api.WithdrawMessage200JSONResponse
		request(memberToken, http.MethodPost, withdrawPath, nil, http.StatusOK, &withdrawn)
		if withdrawn.Id != message || withdrawn.Text != withdrawnText {
			t.Fatalf("withdrawn input: %+v", withdrawn)
		}
	}
	close(release)
	tool := waitTool(memberToken, createdSession.Id, "personal-task-list")
	if tool.Status != "done" || !strings.Contains(tool.Output, privateTitle) {
		t.Fatalf("personal Session Task list: %+v", tool)
	}
	answer := waitHistory(createdSession.Id, "personal Session answered", func(row engine.Item) bool {
		return row.Text == "Tool complete"
	})
	itemPath := fmt.Sprintf("%s/items/%s?entry=%d", personal, tool.ID, tool.EntryID)
	if body := request(memberToken, http.MethodGet, itemPath, nil, http.StatusOK, nil); !bytes.Contains(body, []byte(privateTitle)) {
		t.Fatalf("own item did not include expected tool output: %s", body)
	}
	if page := request(memberToken, http.MethodGet, personal+history, nil, http.StatusOK, nil); bytes.Contains(page, []byte(withdrawnText)) {
		t.Fatalf("withdrawn message reached the native transcript: %s", page)
	}

	newAction := func() map[string]string { return map[string]string{"id": uuid.NewV7().String()} }
	forkInput := map[string]any{"id": uuid.NewV7().String(), "entryId": answer.EntryID}
	for _, token := range []string{ownerToken, otherToken} {
		var list api.SessionList
		request(token, http.MethodGet, botPath+"/sessions", nil, http.StatusOK, &list)
		if slices.ContainsFunc(list.Sessions, func(row api.Session) bool { return row.Id == createdSession.Id }) {
			t.Fatalf("Session list includes foreign Session %d", createdSession.Id)
		}
		for _, path := range []string{personal + history, itemPath} {
			body := request(token, http.MethodGet, path, nil, http.StatusNotFound, nil)
			if bytes.Contains(body, []byte(privateTitle)) || bytes.Contains(body, []byte(privateMessage)) {
				t.Fatalf("foreign Session response disclosed content: %s", body)
			}
		}
		for _, action := range []string{"clear", "compact", "continue", "fork"} {
			var input any = newAction()
			if action == "fork" {
				input = forkInput
			}
			request(token, http.MethodPost, personal+"/"+action, input, http.StatusNotFound, nil)
		}
	}
	var ownSessions api.SessionList
	request(memberToken, http.MethodGet, botPath+"/sessions", nil, http.StatusOK, &ownSessions)
	if !slices.ContainsFunc(ownSessions.Sessions, func(row api.Session) bool { return row.Id == createdSession.Id && row.Title == privateMessage }) {
		t.Fatalf("member's Session list: %+v", ownSessions.Sessions)
	}
	var fork api.ForkSession201JSONResponse
	request(memberToken, http.MethodPost, personal+"/fork", forkInput, http.StatusCreated, &fork)
	var forkView api.Session
	request(memberToken, http.MethodGet, sessionPath(fork.SessionId), nil, http.StatusOK, &forkView)
	if forkView.ForkedFrom == nil || forkView.ForkedFrom.Id != createdSession.Id {
		t.Fatalf("fork has no source: %+v", forkView)
	}
	waitHistory(fork.SessionId, "fork contains the copied message", func(row engine.Item) bool { return row.Text == privateMessage })
	for _, token := range []string{ownerToken, otherToken} {
		request(token, http.MethodGet, sessionPath(fork.SessionId)+history, nil, http.StatusNotFound, nil)
	}

	calls <- toolCall{fail: true}
	sendPersonal("Try again after the local model failure")
	waitHistory(createdSession.Id, "settled fixture model failure", func(row engine.Item) bool { return row.Kind == "error" })
	continued := queue("task_list", "personal-continued-list", tasktools.TaskListArgs{}, nil)
	request(memberToken, http.MethodPost, personal+"/continue", newAction(), http.StatusAccepted, nil)
	waitOffered("task_list", continued)
	if row := waitTool(memberToken, createdSession.Id, "personal-continued-list"); row.Status != "done" {
		t.Fatalf("continued Session: %+v", row)
	}
	request(memberToken, http.MethodPost, personal+"/compact", newAction(), http.StatusAccepted, nil)
	if row := waitHistory(createdSession.Id, "settled manual compaction", func(row engine.Item) bool {
		return row.Boundary == "compaction"
	}); row.Status == "failed" {
		t.Fatalf("manual compaction failed: %+v", row)
	}

	for _, resource := range []struct{ kind, id string }{{"bot", "coder"}, {"provider", "fixture"}} {
		grant := account.Grant{Actor: "owner", User: member.ID, Kind: resource.kind, ID: resource.id}
		if err := grant.Set(ctx, conn, false); err != nil {
			t.Fatal(err)
		}
		var revoked api.Session
		request(memberToken, http.MethodGet, personal, nil, http.StatusOK, &revoked)
		if revoked.ReadOnly == nil || !*revoked.ReadOnly {
			t.Fatalf("revoked %s Session still advertises writes: %+v", resource.kind, revoked)
		}
		request(memberToken, http.MethodGet, itemPath, nil, http.StatusOK, nil)
		request(memberToken, http.MethodGet, personal+history, nil, http.StatusOK, nil)
		request(memberToken, http.MethodGet, personal+"/context", nil, http.StatusOK, nil)
		request(memberToken, http.MethodPost, botPath+"/sessions", nil, http.StatusForbidden, nil)
		request(memberToken, http.MethodPost, personal+"/seen", nil, http.StatusForbidden, nil)
		request(memberToken, http.MethodPost, personal+"/messages", api.MessageInput{
			Id: uuid.NewV7().String(), Text: "This input has no current grant",
		}, http.StatusForbidden, nil)
		request(memberToken, http.MethodPost, withdrawPath, nil, http.StatusForbidden, nil)
		for _, action := range []string{"clear", "compact", "continue", "fork"} {
			var input any = newAction()
			if action == "fork" {
				input = forkInput
			}
			request(memberToken, http.MethodPost, personal+"/"+action, input, http.StatusForbidden, nil)
		}
		if err := grant.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}
	reset := newAction()
	reset["handoff"] = "Keep this authorized handoff"
	request(memberToken, http.MethodPost, personal+"/clear", reset, http.StatusAccepted, nil)
	waitHistory(createdSession.Id, "durable reset handoff", func(row engine.Item) bool { return row.Text == reset["handoff"] })
	request(memberToken, http.MethodGet, itemPath, nil, http.StatusOK, nil)

	openChanges := func(token string) (*bufio.Scanner, func()) {
		t.Helper()
		streamCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/api/events/stream", nil)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := srv.Client().Do(req)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		closeStream := func() { stop(); _ = res.Body.Close() }
		t.Cleanup(closeStream)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("changes stream status: %d", res.StatusCode)
		}
		scanner := bufio.NewScanner(res.Body)
		if ready := readTestSSE(t, scanner); ready != "event: ready\ndata: {}" {
			t.Fatalf("changes stream readiness: %q", ready)
		}
		return scanner, closeStream
	}
	memberChanges, stopMember := openChanges(memberToken)
	defer stopMember()
	ownerChanges, stopOwner := openChanges(ownerToken)
	defer stopOwner()
	otherChanges, stopOther := openChanges(otherToken)
	defer stopOther()

	create("Member's Board invalidation")
	if frame := readTestSSE(t, memberChanges); frame != "event: invalidate\ndata: {\"topics\":[\"board\"]}" {
		t.Fatalf("member Task invalidation: %q", frame)
	}
	// Give each other subscriber an event of its own. The first frame must be
	// that event and must contain no coalesced topic from the member.
	for _, recipient := range []struct {
		token  string
		stream *bufio.Scanner
	}{{ownerToken, ownerChanges}, {otherToken, otherChanges}} {
		request(recipient.token, http.MethodPost, botPath+"/sessions", nil, http.StatusCreated, nil)
		if frame := readTestSSE(t, recipient.stream); frame != "event: invalidate\ndata: {\"topics\":[\"sessions\"]}" {
			t.Fatalf("foreign Task invalidation leaked to recipient: %q", frame)
		}
	}
	request(ownerToken, http.MethodPatch, "/api/settings/users/"+member.ID, map[string]bool{"disabled": true}, http.StatusNoContent, nil)
	if memberChanges.Scan() || memberChanges.Err() != nil {
		t.Fatalf("suspended stream should end cleanly: %q, %v", memberChanges.Text(), memberChanges.Err())
	}
	request(memberToken, http.MethodGet, "/api/events/stream", nil, http.StatusUnauthorized, nil)
}
