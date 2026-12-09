package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

func waitQuickAsk[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case value := <-events:
		return value
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Quick Ask request")
		var zero T
		return zero
	}
}

func TestUserSendsRetriesAndStopsFromQuickAsk(t *testing.T) {
	t.Parallel()
	messages := make(chan api.MessageInput, 2)
	aborts := make(chan string, 2)
	stopped := make(chan struct{}, 1)
	const runTarget = "run /?+"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"bots":[{"id":"other","name":"Other"},{"id":"default","name":"Default Bot"}]}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"id":4}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/4/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: snapshot\ndata: {\"type\":\"snapshot\",\"items\":[{\"kind\":\"assistant\",\"id\":\"big\",\"text\":\"%s\"},{\"kind\":\"tool\",\"id\":\"tool\",\"name\":\"Read notes\"}],\"running\":true,\"runTarget\":%q}\n\n", strings.Repeat("x", 70*1024), runTarget)
		w.(http.Flusher).Flush()
		// Send a new run target only after the first stop hit a conflict.
		select {
		case <-stopped:
			_, _ = fmt.Fprint(w, "event: run\ndata: {\"type\":\"run\",\"running\":true,\"runTarget\":\"later\"}\n\n")
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
		}
		<-r.Context().Done()
	})
	var sent atomic.Bool
	mux.HandleFunc("POST /api/bots/default/sessions/4/messages", func(w http.ResponseWriter, r *http.Request) {
		var input api.MessageInput
		if err := json.UnmarshalRead(r.Body, &input); err != nil {
			t.Error(err)
		}
		messages <- input
		if !sent.Swap(true) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/bots/default/sessions/4/abort", func(w http.ResponseWriter, r *http.Request) {
		aborts <- r.URL.Query().Get("runTarget")
		w.WriteHeader(http.StatusConflict)
		stopped <- struct{}{}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	app, panel := startQuickAskTest(t, func() quickAskWorkspace { return quickAskWorkspace{client: &workspaceClient{origin: server.URL}} })
	app.Post(panel.Toggle)
	view := app.Surface("index:1")
	view.WaitFor(`text:"Read notes"`, 10*time.Second)
	view.Find(`text:"Default Bot"`)
	view.Focus("id:composer")
	view.Type("id:composer", "Review this")
	view.Key("Return")
	firstMessage := waitQuickAsk(t, messages)
	id, err := uuid.Parse(firstMessage.Id)
	if err != nil || id[6]>>4 != 7 || firstMessage.Text != "Review this" {
		t.Fatalf("message = %+v, %v", firstMessage, err)
	}
	view.WaitFor(`text:"Could not send. Try again."`, 10*time.Second)
	view.Key("Return")
	if got := waitQuickAsk(t, messages); got.Id != firstMessage.Id || got.Text != firstMessage.Text {
		t.Fatalf("send retry = %+v, first = %+v", got, firstMessage)
	}
	view.WaitFor(`role:button Stop`, 10*time.Second)
	view.Press(`role:button Stop`)
	if got := waitQuickAsk(t, aborts); got != runTarget {
		t.Fatalf("Stop target = %q", got)
	}
	view.WaitFor(`text:"That run has already changed."`, 10*time.Second)
	view.Key("Escape")
	view.WaitForGone("id:composer", 10*time.Second)
	if len(aborts) != 0 {
		t.Fatal("Stop retried against a different run")
	}
}

func TestUserHidesQuickAskWithoutKeepingLocalRequestsOpen(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{}, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"bots":[{"id":"default"}]}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"id":5}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/5/events", func(w http.ResponseWriter, r *http.Request) {
		defer func() { ended <- struct{}{} }()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"snapshot\",\"items\":[]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	if target := nsgotest.Target(); target != "" && target != "macos" {
		t.Skip("requires a macOS panel")
	}
	var main, panel *desktop.Window
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(dexTheme())
		main = cx.CurrentWindow()
		panel = openQuickAsk(cx, func() quickAskWorkspace {
			return quickAskWorkspace{client: &workspaceClient{origin: localWorkspaceTarget, local: mux}}
		}, main.Focus, func(string) {})
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.Post(panel.Toggle)
	view := app.Surface("index:1")
	if !view.Config().HideOnBlur {
		t.Fatal("panel does not hide on blur")
	}
	view.WaitFor(`text:"Start with a question"`, 10*time.Second)
	if !view.Find("id:composer").Focused {
		t.Fatal("composer did not get focus")
	}
	view.Key("Escape")
	view.WaitForGone("id:composer", 10*time.Second)
	waitQuickAsk(t, ended)

	app.Post(panel.Toggle)
	view.WaitFor(`text:"Start with a question"`, 10*time.Second)
	if nsgotest.Target() == "macos" {
		if !view.WindowState().Focused {
			t.Log("Did not test native blur: the panel is not a key window.")
			return
		}
		app.Post(main.Focus)
	} else {
		// The headless model records HideOnBlur but does not hide on a focus change.
		app.Post(panel.Hide)
	}
	view.WaitForGone("id:composer", 10*time.Second)
	waitQuickAsk(t, ended)
}

func TestUserKeepsQuickAskDraftAcrossHideAndClearsOnWorkspaceChange(t *testing.T) {
	t.Parallel()

	// Given Quick Ask is connected to a workspace where the first send fails.
	messages := make(chan api.MessageInput, 2)
	var sent atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"bots":[{"id":"default"}]}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"id":5}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/5/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"snapshot\",\"items\":[]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /api/bots/default/sessions/5/messages", func(w http.ResponseWriter, r *http.Request) {
		var input api.MessageInput
		if err := json.UnmarshalRead(r.Body, &input); err != nil {
			t.Error(err)
		}
		messages <- input
		if !sent.Swap(true) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	first, second := httptest.NewServer(mux), httptest.NewServer(mux)
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	var panel *desktop.Window
	var target *core.Signal[string]
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		target = core.NewSignal(cx, first.URL)
		panel = openQuickAsk(cx, func() quickAskWorkspace {
			return quickAskWorkspace{client: &workspaceClient{origin: target.Get()}}
		}, cx.CurrentWindow().Focus, func(string) {})
		return core.View{}
	})
	view := app.Surface("index:1")
	open := func() {
		app.Post(panel.Toggle)
		view.WaitFor(`text:"Start with a question"`, 10*time.Second)
	}
	hide := func() {
		view.Key("Escape")
		view.WaitForGone("id:composer", 10*time.Second)
	}
	requireDraft := func(want string) {
		t.Helper()
		if got := view.Find("id:composer").Text; got != want {
			t.Fatalf("Quick Ask draft = %q, want %q", got, want)
		}
	}
	open()
	const prompt = "Review this after reopening"
	view.Type("id:composer", prompt)

	// When the panel hides and opens on the same workspace, then it restores the draft.
	hide()
	open()
	requireDraft(prompt)
	view.Key("Return")
	message := waitQuickAsk(t, messages)
	if message.Id == "" || message.Text != prompt {
		t.Fatalf("first send = %+v", message)
	}
	view.WaitFor(`text:"Could not send. Try again."`, 10*time.Second)

	// When the panel hides after a failed send, then reopening can retry with the same ID.
	hide()
	open()
	requireDraft(prompt)
	view.Key("Return")
	if retry := waitQuickAsk(t, messages); retry.Id != message.Id || retry.Text != message.Text {
		t.Fatalf("retry = %+v, first send = %+v", retry, message)
	}
	view.WaitUntil(10*time.Second, func() bool { return view.Find("id:composer").Text == "" })

	// When the workspace changes while the panel is hidden, then neither workspace shows the old draft.
	view.Type("id:composer", "Only for the first workspace")
	hide()
	app.Post(func() { target.Set(second.URL) })
	open()
	requireDraft("")
	hide()
	app.Post(func() { target.Set(first.URL) })
	open()
	requireDraft("")
}

func TestUserDoesNotRecoverAConfirmedQuickAskDraftAfterHide(t *testing.T) {
	t.Parallel()

	// Given the local workspace can confirm a send as the panel closes.
	started, accepted := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"bots":[{"id":"default"}]}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"id":5}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/5/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"snapshot\",\"items\":[]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /api/bots/default/sessions/5/messages", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		// A local handler can return a confirmed response after the chat cancels its context.
		<-r.Context().Done()
		w.WriteHeader(http.StatusAccepted)
		close(accepted)
	})
	app, panel := startQuickAskTest(t, func() quickAskWorkspace {
		return quickAskWorkspace{client: &workspaceClient{origin: localWorkspaceTarget, local: mux}}
	})
	app.Post(panel.Toggle)
	view := app.Surface("index:1")
	view.WaitFor(`text:"Start with a question"`, 10*time.Second)

	// When the user hides the panel during a send, the local workspace still confirms it.
	view.Type("id:composer", "Send before hiding")
	view.Key("Return")
	waitQuickAsk(t, started)
	view.Key("Escape")
	view.WaitForGone("id:composer", 10*time.Second)
	waitQuickAsk(t, accepted)

	// Then reopening Quick Ask does not restore the sent draft.
	app.Post(panel.Toggle)
	view.WaitFor(`text:"Start with a question"`, 10*time.Second)
	view.WaitUntil(10*time.Second, func() bool { return view.Find("id:composer").Text == "" })
}

func TestUserReconnectsQuickAskAndLeavesWorkspace(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{}, 1)
	var streams atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"bots":[{"id":"default"}]}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"id":5}`)
	})
	mux.HandleFunc("GET /api/bots/default/sessions/5/events", func(w http.ResponseWriter, r *http.Request) {
		n := streams.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"snapshot\",\"items\":[{\"kind\":\"assistant\",\"id\":\"reply\",\"text\":\"Snapshot %d\"}]}\n\n", n)
		w.(http.Flusher).Flush()
		if n > 1 {
			<-r.Context().Done()
			ended <- struct{}{}
		}
	})
	var panel *desktop.Window
	var online *core.Signal[bool]
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		online = core.NewSignal(cx, true)
		panel = openQuickAsk(cx, func() quickAskWorkspace {
			if !online.Get() {
				return quickAskWorkspace{}
			}
			return quickAskWorkspace{client: &workspaceClient{origin: localWorkspaceTarget, local: mux}}
		}, cx.CurrentWindow().Focus, func(string) {})
		return core.View{}
	})
	app.Post(panel.Toggle)
	view := app.Surface("index:1")
	view.WaitFor(`text:"Snapshot 1"`, 10*time.Second)
	view.Press(`role:button Reconnect`)
	view.WaitFor(`text:"Snapshot 2"`, 10*time.Second)
	view.WaitForGone(`text:"Snapshot 1"`, 10*time.Second)
	app.Post(func() { online.Set(false) })
	view.WaitFor(`text:"Connect to a workspace"`, 10*time.Second)
	waitQuickAsk(t, ended)
}

func TestUserGetsSignInNoticeFromQuickAsk(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("Quick Ask used sign-in details")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	app, panel := startQuickAskTest(t, func() quickAskWorkspace { return quickAskWorkspace{client: &workspaceClient{origin: server.URL}} })
	app.Post(panel.Toggle)
	view := app.Surface("index:1")
	view.WaitFor(`text:"Sign in with Dex"`, 10*time.Second)
	view.Press(`role:button Open Main Window`)
	view.WaitForGone(`text:"Sign in with Dex"`, 10*time.Second)
}

func TestUserChatsInQuickAskOnASignedInHTTPSServer(t *testing.T) {
	t.Parallel()
	const token = "quick-ask-test-token"
	dex := startNativeDex(t, token)
	server := httptest.NewTLSServer(dex.Handler())
	t.Cleanup(server.Close)
	client := &workspaceClient{origin: server.URL, token: token, transport: server.Client().Transport}
	setNativeTestModel(t, client, "echo")

	var credential *core.Signal[string]
	var panel *desktop.Window
	native := startMacDesktop(t, func(cx *core.Scope) core.Node {
		credential = core.NewSignal(cx, token)
		panel = openQuickAsk(cx, func() quickAskWorkspace {
			return quickAskWorkspace{client: &workspaceClient{origin: client.origin, token: credential.Get(), transport: client.transport}}
		}, cx.CurrentWindow().Focus, func(string) {})
		return core.View{}
	})
	native.Post(panel.Toggle)
	view := native.Surface("index:1")
	view.WaitFor("text:Start with a question", 15*time.Second)
	view.Type("id:composer", "Hello from HTTPS")
	view.Key("Return")
	view.WaitFor("text:echo: Hello from HTTPS", 15*time.Second)
	for _, rejected := range []string{"", "wrong-token"} {
		view.Key("Escape")
		view.WaitForGone("text:Quick Ask", 10*time.Second)
		native.Post(func() { credential.Set(rejected); panel.Toggle() })
		view.WaitFor("text:Sign in with Dex", 10*time.Second)
		if view.Exists("id:composer") {
			t.Fatal("Quick Ask admitted a chat without a valid credential")
		}
	}
}

func startQuickAskTest(t *testing.T, workspace func() quickAskWorkspace) (*nsgotest.App, *desktop.Window) {
	t.Helper()
	var panel *desktop.Window
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(dexTheme())
		panel = openQuickAsk(cx, workspace, cx.CurrentWindow().Focus, func(string) {})
		return core.View{}
	})
	return app, panel
}

func TestUserCanCancelLocalQuickAskDuringAFlush(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan struct{})
	flushing := make(chan struct{})
	client := workspaceClient{local: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		defer close(ended)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"snapshot\",\"items\":[]}\n\n")
		w.(http.Flusher).Flush()
		_, _ = fmt.Fprint(w, strings.Repeat("x", 70*1024))
		close(flushing)
		w.(http.Flusher).Flush()
	})}
	_ = client.streamSession(ctx, "/api/events", func(string, []byte) {
		waitQuickAsk(t, flushing)
		cancel()
		// Keep the reader in this callback until the handler exits.
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			t.Fatal("cancel did not unblock the local SSE flush")
		}
	})
	if ctx.Err() == nil {
		t.Fatal("the stream did not deliver the snapshot")
	}
}
