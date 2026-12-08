package main

import (
	"bytes"
	"cmp"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/internal/api"
)

func TestUserAnswersAQuestionAndRetriesTheSameNativeMessage(t *testing.T) {
	t.Parallel()
	dex := startNativeDex(t, "")
	answers := make(chan api.MessageInput, 3)
	var declined atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var input api.MessageInput
			if err := json.Unmarshal(raw, &input); err == nil && input.AnswersQuestionId != nil {
				answers <- input
				if !declined.Swap(true) {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			}
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	client := &workspaceClient{origin: server.URL}
	setNativeTestModel(t, client, "tool")
	session, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:native-composer-input", 15*time.Second)
	app.Type("id:native-composer-input", `ask_user {"question":"Which notes?","options":["First","Second"]}`)
	app.WaitUntil(15*time.Second, func() bool { return !app.Find("role:button Send").Props.Disabled })
	// Submit from the focused editor, without pointer hit testing while the
	// multi-line composer resizes to fit the tool prompt.
	app.Key("enter")
	app.WaitFor("id:question-card", 15*time.Second)
	app.Find("id:question-card >> text:Which notes?")
	q, err := client.GetSession(t.Context(), "default", session.Id)
	if err != nil || q.Question == nil {
		t.Fatalf("question = %+v, error = %v", q.Question, err)
	}
	setNativeTestModel(t, client, "echo")
	app.Press("role:button A. First")
	first := waitQuickAsk(t, answers)
	app.WaitFor("text:request returned HTTP 503", 10*time.Second)
	app.Press("role:button A. First")
	retry := waitQuickAsk(t, answers)
	if first.Id == "" || retry.Id != first.Id || retry.Text != "First" || *retry.AnswersQuestionId != q.Question.Id {
		t.Fatalf("answers = %+v, %+v", first, retry)
	}
	app.WaitFor("text:echo: Answer to: Which notes?", 15*time.Second)
}

func TestUserChoosesAModelAndSendsAPickedFile(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t, "")
	path := filepath.Join(t.TempDir(), "picked.txt")
	if err := os.WriteFile(path, []byte("Picked file contents"), 0600); err != nil {
		t.Fatal(err)
	}
	models, err := loadJSON[api.ModelList](t.Context(), client, "/api/models")
	if err != nil {
		t.Fatal(err)
	}
	modelLabel := ""
	for _, model := range models.Models {
		if model.Provider == "faux" && model.Id == "think" {
			modelLabel = model.Provider + " / " + cmp.Or(model.Name, model.Id)
			break
		}
	}
	if modelLabel == "" {
		t.Fatal("the temporary Dex workspace did not expose the reasoning model")
	}
	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:native-composer-input", 15*time.Second)
	app.WaitUntil(15*time.Second, func() bool { return !app.Find("role:button Model and thinking").Props.Disabled })
	app.Press("role:button Model and thinking")
	app.Press("id:model-picker")
	app.Press("text:" + modelLabel)
	app.Press("id:thinking-picker")
	app.Press("text:low")
	app.Press("role:button Apply")
	app.WaitForGone("id:model-picker", 15*time.Second)
	main, err := client.GetMainSession(t.Context(), "default")
	if err != nil || main.Settings.Provider != "faux" || main.Settings.ModelID != "think" || main.Settings.ThinkingLevel != "low" {
		t.Fatalf("model override = %+v, %v", main.Settings, err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Path: path, Name: "picked.txt", MIME: "text/plain"}}
	}
	app.Press("role:button Attach files")
	app.WaitFor("role:button Remove attachment: picked.txt", 15*time.Second)
	app.Type("id:native-composer-input", "Review the picked file")
	app.Press("role:button Send")
	app.WaitForGone("role:button Remove attachment: picked.txt", 15*time.Second)
	app.WaitFor("text:picked.txt", 15*time.Second)
	app.WaitFor("text:think low: Review the picked file", 15*time.Second)
}

func TestUserSharesToNativeMainAndCanRemoveTheAttachment(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the headless mobile share driver")
	}
	path := filepath.Join(t.TempDir(), "shared-notes.txt")
	if err := os.WriteFile(path, []byte("Shared file contents"), 0600); err != nil {
		t.Fatal(err)
	}
	app := nsgotest.Start(t, root, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	app.WaitFor("id:bots-view", 15*time.Second)
	app.ReceiveShare(core.SharedItem{Text: "Shared to native Main"}, core.SharedItem{Name: "shared-notes.txt", Path: path, MIME: "text/plain"})
	app.WaitFor("id:native-composer-input", 15*time.Second)
	app.WaitFor("role:button Remove attachment: shared-notes.txt", 15*time.Second)
	if draft := app.Find("id:native-composer-input").Text; draft != "Shared to native Main" {
		t.Fatalf("shared draft = %q", draft)
	}
	app.Press("role:button Remove attachment: shared-notes.txt")
	app.WaitForGone("role:button Remove attachment: shared-notes.txt", 10*time.Second)
	if app.Exists("id:dex-workspace") {
		t.Fatal("sharing left the native workspace")
	}
}

func TestUserRetriesOnlyFailedSharedFilesAfterLeavingChat(t *testing.T) {
	t.Parallel()
	dex := startNativeDex(t, "")
	var requests atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/uploads") && requests.Add(1) == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	app := desktopTestWorkspace(t, &workspaceClient{origin: remote.URL})
	app.WaitFor("id:native-composer-input", 15*time.Second)
	file := func(name string) core.SharedItem {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		return core.SharedItem{Name: name, Path: path, MIME: "text/plain"}
	}
	app.ReceiveShare(core.SharedItem{Text: "Shared text"}, file("first.txt"), file("retry.txt"))
	app.WaitFor("role:button Remove attachment: first.txt", 15*time.Second)
	app.WaitFor("text:Files waiting to upload: retry.txt", 15*time.Second)
	app.ChooseMenu("File", "Open Board")
	app.WaitFor("id:board-view", 10*time.Second)
	const bot = "id:desktop-sidebar >> role:button Dex"
	app.WaitFor(bot, 10*time.Second)
	app.AccessibilityAction(bot, core.ActionActivate)
	app.WaitFor("role:button Retry shared files", 10*time.Second)
	app.Press("role:button Retry shared files")
	app.WaitFor("role:button Remove attachment: retry.txt", 15*time.Second)
	app.WaitForGone("role:button Retry shared files", 10*time.Second)
	if requests.Load() != 3 || app.Find("id:native-composer-input").Text != "Shared text" {
		t.Fatal("retry duplicated the successful upload or lost the text draft")
	}
}

func TestUserConfirmsExternalMarkdownLinksAndKeepsDexLinksNative(t *testing.T) {
	t.Parallel()
	var routed nativeRoute
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		button := func(label, link string) core.Node {
			return ui.Button{Text: label, OnPress: func() { handleMarkdownLink(cx, link, func(r nativeRoute) { routed = r }) }}
		}
		return core.View{Children: []core.Node{button("Board link", "/board/T-12"), button("Web link", "https://example.com/notes"), button("Unsupported link", "file:///note")}}
	})
	app.Press("role:button Board link")
	app.Press("role:button Unsupported link")
	if routed.path() != "/board/T-12" || len(app.OpenedURLs) != 0 || len(app.Alerts()) != 0 {
		t.Fatal("the native route or unsupported link escaped the workspace")
	}
	app.Press("role:button Web link")
	if len(app.Alerts()) != 1 || len(app.OpenedURLs) != 0 {
		t.Fatal("the external URL opened before confirmation")
	}
	app.Answer(1)
	if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != "https://example.com/notes" {
		t.Fatalf("opened URLs = %v", app.OpenedURLs)
	}
}

func TestUserKeepsBothHistoryStreamsAndToolResultsAcrossReconnect(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	serveJSON := func(path, raw string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, raw)
		})
	}
	serveJSON("/api/health", `{}`)
	serveJSON("/api/bots", `{"bots":[{"id":"default","name":"Default Bot"}]}`)
	serveJSON("/api/events/held", `{"total":0,"events":[]}`)
	serveJSON("/api/board/attention", `{"sessions":[]}`)
	serveJSON("/api/bots/default/sessions/main", `{"id":12,"main":true}`)
	serveJSON("/api/bots/default/sessions/12", `{"id":12,"main":true,"settings":{},"acpInteraction":{"id":"permission-1","cli":"Fixture CLI","title":"Choose permission","options":[{"optionId":"deny-stable","kind":"reject_always","name":"Reject future requests"},{"optionId":"allow-stable","kind":"allow_once","name":"This file"}]}}`)
	mux.HandleFunc("GET /api/bots/default/sessions/12/items/tool-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("entry") != "9" {
			t.Errorf("tool entry = %q", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"id":"tool-1","kind":"tool","entryId":9,"name":"Inspect notes","args":{},"output":"Full tool output"}`)
	})
	const sessionPath = "/api/bots/default/sessions/12"
	mux.HandleFunc("GET /api/events/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: ready\ndata: {}\n\n")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	var connections atomic.Int32
	drop := make(chan struct{})
	hydrate, publish := make(chan struct{}), make(chan struct{})
	mux.HandleFunc("GET "+sessionPath+"/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(kind, body string) {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, body)
			_ = http.NewResponseController(w).Flush()
		}
		if connections.Add(1) == 1 {
			send("snapshot", `{"running":false,"historyBefore":8,"items":[{"id":"u","kind":"user","text":"Current prompt","entryId":8,"at":1500}]}`)
			send("run", `{"running":true,"runTarget":"run-1"}`)
			send("item", `{"item":{"id":"tool-1","kind":"tool","name":"Inspect notes","entryId":9,"truncated":true,"status":"done"}}`)
			send("item", `{"item":{"id":"reply","kind":"assistant","text":"Live","entryId":10}}`)
			send("append", `{"id":"reply","text":" reply"}`)
			send("item", `{"item":{"id":"report","kind":"session_result","title":"Child project","childSessionId":99,"entryId":11,"at":1600}}`)
			send("child", `{"botId":"default","sessionId":99,"state":"waiting"}`)
			select {
			case <-hydrate:
			case <-r.Context().Done():
				return
			}
			send("notifications", `{"initial":true,"notifications":[{"id":"new","text":"Current notice","at":1700}],"nextBeforeNotification":"notice-cursor"}`)
			select {
			case <-publish:
			case <-r.Context().Done():
				return
			}
			send("notifications", `{"notifications":[{"id":"fresh","text":"Live native notification","at":1800}]}`)
			select {
			case <-drop:
				return
			case <-r.Context().Done():
				return
			}
		}
		send("snapshot", `{"running":false,"historyBefore":8,"items":[{"id":"u","kind":"user","text":"Current prompt","entryId":8,"at":1500},{"id":"reply","kind":"assistant","text":"Reconnected reply","entryId":10}]}`)
		<-r.Context().Done()
	})
	cursors := make(chan string, 3)
	mux.HandleFunc("GET "+sessionPath+"/history", func(w http.ResponseWriter, r *http.Request) {
		cursors <- r.URL.Query().Get("before") + "/" + r.URL.Query().Get("beforeNotification")
		fmt.Fprint(w, `{"items":[{"id":"old","kind":"user","entryId":1,"text":"Earlier prompt","at":1000},{"id":"u","kind":"user","entryId":8,"text":"Overlap"}],"notifications":[{"id":"old-notice","text":"Earlier notice","at":1100}]}`)
	})
	stopped := make(chan string, 1)
	mux.HandleFunc("POST "+sessionPath+"/abort", func(w http.ResponseWriter, r *http.Request) {
		stopped <- r.URL.Query().Get("runTarget")
		w.WriteHeader(http.StatusNoContent)
	})
	permission := make(chan api.AcpInteractionAnswer, 1)
	mux.HandleFunc("POST "+sessionPath+"/acp-interaction", func(w http.ResponseWriter, r *http.Request) {
		var input api.AcpInteractionAnswer
		if err := json.UnmarshalRead(r.Body, &input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		permission <- input
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	app := desktopTestWorkspace(t, &workspaceClient{origin: server.URL})
	app.WaitFor("text:Live reply", 15*time.Second)
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Lifecycle: core.LifecycleInactive})
	close(hydrate)
	app.WaitFor("text:Current notice", 10*time.Second)
	app.Find("text:Waiting")
	app.Press("role:button Stop")
	if target := waitQuickAsk(t, stopped); target != "run-1" {
		t.Fatalf("stopped run target = %q", target)
	}
	const rejectOption = "role:button Always reject · Reject future requests"
	app.WaitUntil(10*time.Second, func() bool { return !app.Find(rejectOption).Props.Disabled })
	app.Press(rejectOption)
	if got := waitQuickAsk(t, permission); got != (api.AcpInteractionAnswer{InteractionID: "permission-1", Action: "select", OptionID: "deny-stable"}) {
		t.Fatalf("ACP answer = %+v", got)
	}
	app.Press("role:button Load earlier history")
	if got := waitQuickAsk(t, cursors); got != "8/notice-cursor" {
		t.Fatalf("history cursors = %q", got)
	}
	app.WaitFor("text:Earlier notice", 10*time.Second)
	if app.Exists("text:Overlap") {
		t.Fatal("the history page replaced a live item")
	}
	if !app.Exists("text:Inspect notes") {
		app.Press("role:button Show work")
	}
	app.Press("text:Inspect notes")
	app.WaitFor("text:Full tool output", 10*time.Second)
	if len(app.Notifications) != 0 {
		t.Fatal("initial or historical notices raised system notifications")
	}
	close(publish)
	app.WaitUntil(10*time.Second, func() bool { return len(app.Notifications) == 1 })
	notice := app.Notifications[0]
	if notice.Body != "Live native notification" {
		t.Fatalf("notification = %+v", notice)
	}
	close(drop)
	app.WaitFor("text:Reconnected reply", 15*time.Second)
	app.Find("text:Earlier prompt")
	app.Find("text:Earlier notice")
	if len(app.QueryMounted("text:Current prompt")) != 1 {
		t.Fatal("reconnect duplicated the overlap")
	}
	app.ChooseMenu("File", "Open Board")
	app.WaitFor("id:board-view", 10*time.Second)
	app.PressNotification(notice.ID)
	app.WaitFor("id:chat-view", 10*time.Second)
	app.WaitFor("text:Reconnected reply", 10*time.Second)
}
