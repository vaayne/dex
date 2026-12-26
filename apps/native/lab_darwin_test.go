//go:build darwin && !ios

package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/internal/inapp"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserSwitchesLabSessionsWithDrafts(t *testing.T) {
	t.Parallel()
	// Given a private Mac workspace with no remote server.
	dir := t.TempDir()
	rt, err := inapp.Start(t.Context(), inapp.Config{DataDir: dir, LabHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	c := &workspaceClient{origin: localWorkspaceTarget, local: rt.Handler()}
	created := watchLabCreates(t, c)
	a := startMacDesktop(t, func(cx *core.Scope) core.Node { return labView(cx, c, dir) })
	// When the user changes sessions and searches for Main.
	a.WaitFor("id:composer", 10*time.Second)
	a.WaitFor("text:Ready", 10*time.Second)
	a.Type("id:composer", "保留草稿")
	a.Key("mod+n")
	a.WaitFor(fmt.Sprintf("text:\"Session %d\"", created()), 10*time.Second)
	a.WaitUntil(10*time.Second, func() bool { return a.Find("id:composer").Text == "" })
	a.Key("mod+k")
	a.WaitFor("id:lab-search", 10*time.Second)
	// Then the original draft returns with its session.
	a.Key("Return")
	a.WaitFor("text:保留草稿", 10*time.Second)
	a.Press("role:button Toggle sidebar")
	a.WaitForGone("text:Dex >> nth=1", 10*time.Second)
	a.Press("role:button Toggle details")
	a.WaitForGone("role:button Edit bot", 10*time.Second)
	a.Press("role:button Toggle details")
	a.Press("role:button Toggle sidebar")
	a.Key("mod+k")
	a.WaitFor("id:lab-search", 10*time.Second)
	a.Key("Escape")
	a.WaitForGone("id:lab-search", 10*time.Second)
	if !a.Find("id:composer").Focused {
		t.Fatal("focus left the composer")
	}
	for _, pref := range []struct{ button, initial, updated string }{
		{"Edit bot", "Dex", "Renamed"}, {"Settings", "", "22:00-06:00"},
	} {
		edit := func(want string) {
			t.Helper()
			a.Press("role:button " + pref.button)
			a.WaitFor("id:lab-setting", 10*time.Second)
			a.WaitUntil(10*time.Second, func() bool { v := a.Find("id:lab-setting"); return !v.Props.Disabled && v.Text == want })
		}
		edit(pref.initial)
		a.Focus("id:lab-setting")
		a.Key("mod+a")
		a.Type("id:lab-setting", pref.updated)
		a.Press("role:button Save")
		a.WaitForGone("id:lab-setting", 10*time.Second)
		// The refresh replaces the Edit bot button in the details pane.
		if pref.button == "Edit bot" {
			a.WaitFor("text:"+pref.updated+" >> nth=1", 10*time.Second)
		}
		edit(pref.updated)
		a.Press("role:button Cancel")
		a.WaitForGone("id:lab-setting", 10*time.Second)
	}
}

func TestUserFollowsLabChildAcrossBots(t *testing.T) {
	t.Parallel()
	// Given a Studio session whose child runs on Research.
	root := t.TempDir()
	rt, err := inapp.Start(t.Context(), inapp.Config{DataDir: filepath.Join(root, "data"), LabHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	c := &workspaceClient{origin: localWorkspaceTarget, local: rt.Handler()}
	if err := seedLab(ctx, c); err != nil {
		t.Fatal(err)
	}
	var parent api.Session
	if err := c.doJSON(ctx, http.MethodPost, botPath("default")+"/sessions", nil, &parent); err != nil {
		t.Fatal(err)
	}
	if err := c.doJSON(ctx, http.MethodPut, sessionPath("default", parent.Id)+"/settings", map[string]string{"provider": "faux", "modelId": "spawn", "thinkingLevel": "off"}, nil); err != nil {
		t.Fatal(err)
	}
	input := api.MessageInput{Id: uuid.NewV7().String(), Text: `{"bot":"Research","title":"Field study","message":"hello","provider":"faux","modelId":"echo"}`}
	if err := c.SendMessage(ctx, "default", parent.Id, input); err != nil {
		t.Fatal(err)
	}
	var child api.Session
	deadline := time.After(20 * time.Second)
	for child.Id == 0 {
		var sessions api.SessionList
		if err := c.doJSON(ctx, http.MethodGet, botPath("default")+"/sessions", nil, &sessions); err != nil {
			t.Fatal(err)
		}
		for _, session := range sessions.Sessions {
			if session.BotId != nil && !session.Busy {
				child = session
				break
			}
		}
		select {
		case <-deadline:
			t.Fatalf("no child in %v", sessions)
		case <-time.After(20 * time.Millisecond):
		}
	}
	created := watchLabCreates(t, c)
	a := startMacDesktop(t, func(cx *core.Scope) core.Node { return labView(cx, c, root) })
	a.WaitFor("text:Ready", 10*time.Second)
	a.Emit("id:dex-workspace", "hostMessage", `{"op":"ready","embedded":false}`)
	main, err := c.GetMainSession(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(path, []byte("public test"), 0600); err != nil {
		t.Fatal(err)
	}
	// Both Bot names must find the same single child.
	for _, query := range []string{"Field study", "Studio Field study", "Research Field study"} {
		a.Key("mod+k")
		a.WaitFor("id:lab-search", 10*time.Second)
		a.Type("id:lab-search >> role:textbox", query)
		if n := len(a.Query("id:lab-search >> role:option Field study")); n != 1 {
			t.Errorf("search %q returned %d copies of the child, want 1", query, n)
		}
		a.Key("Return")
		a.WaitForGone("id:lab-search", 10*time.Second)
	}

	// When the user selects the child and drops a file.
	search := func() {
		a.Key("mod+k")
		a.WaitFor("id:lab-search", 10*time.Second)
		a.Type("id:lab-search >> role:textbox", "Field study")
		a.Key("Return")
		a.WaitForGone("id:lab-search", 10*time.Second)
		a.WaitFor(fmt.Sprintf("text:\"Session %d\"", child.Id), 10*time.Second)
	}
	search()
	a.Type("id:composer", "send study "+strings.Repeat("data ", 120))
	a.DropFiles("id:composer", "file://"+path)
	back := "id:default" + sessionPath("default", main.Id)
	a.Press(back)
	a.WaitUntil(10*time.Second, func() bool { return a.Find("id:composer").Text == "" })
	search()
	a.WaitFor(`text:"Remove: notes.txt"`, 10*time.Second)
	if !a.Find("id:composer").Focused {
		t.Fatal("search did not return focus")
	}
	a.Key("Return")
	a.WaitFor("text:Working", 10*time.Second)
	a.Press(back)
	a.WaitFor("text:Ready", 10*time.Second)
	search()
	// Then only the child receives the upload and reply, even after a second round trip.
	var fileID string
	var last uint64
	seen := 0
	a.WaitUntil(20*time.Second, func() bool {
		commands := a.Find("id:dex-workspace").NativeCommands
		for _, cmd := range commands[seen:] {
			seen++

			if cmd.Name != "hostEvent" {
				continue
			}
			var frame struct {
				Detail struct {
					Generation uint64        `json:"generation"`
					Bot        string        `json:"botId"`
					Session    int64         `json:"sessionId"`
					Items      []engine.Item `json:"items"`
				} `json:"detail"`
			}
			if err := json.Unmarshal([]byte(cmd.Args.(string)), &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Detail.Generation < last {
				t.Fatal("late frame replaced the current session")
			}
			last = frame.Detail.Generation
			for _, item := range frame.Detail.Items {
				if len(item.Attachments) > 0 {
					fileID = item.Attachments[0].ID
				}
				if item.Kind == "assistant" && strings.Contains(item.Text, "echo: send study") && strings.Count(item.Text, "data") == 120 {
					if frame.Detail.Bot != *child.BotId || frame.Detail.Session != child.Id {
						t.Fatal("reply leaked to another session")
					}
					return fileID != ""
				}
			}
		}
		return false
	})
	for _, owner := range []string{"default", *child.BotId} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, botPath(owner)+"/uploads/"+fileID, nil)
		out := httptest.NewRecorder()
		c.local.ServeHTTP(out, req)
		if (owner == *child.BotId) != (out.Code == http.StatusOK && out.Body.String() == "public test") {
			t.Fatalf("upload for %s: %d", owner, out.Code)
		}
	}
	a.Press(back)
	search()
	a.WaitUntil(10*time.Second, func() bool { return a.Find("id:composer").Text == "" })

	// New sessions belong to Research from either sidebar group.
	for _, source := range []string{"default", *child.BotId} {
		a.Press("id:" + source + sessionPath(*child.BotId, child.Id))
		a.WaitFor(fmt.Sprintf("text:\"Session %d\"", child.Id), 10*time.Second)
		a.Key("mod+n")
		id := created()
		a.WaitFor(fmt.Sprintf("text:\"Session %d\"", id), 10*time.Second)
		if id == child.Id || len(a.Query("id:"+*child.BotId+sessionPath(*child.BotId, id))) != 1 || !a.Exists("text:Research >> nth=1") {
			t.Errorf("new session from group %s did not open under Research", source)
		}
	}
}

// Observe the server's ID even when the sidebar omits an empty session.
func watchLabCreates(t *testing.T, c *workspaceClient) func() int64 {
	t.Helper()
	handler := c.local
	responses := make(chan []byte, 1)
	c.local = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions") {
			responses <- w.(*httptest.ResponseRecorder).Body.Bytes()
		}
	})
	return func() int64 {
		t.Helper()
		select {
		case body := <-responses:
			var session api.Session
			if err := json.Unmarshal(body, &session); err != nil || session.Id == 0 {
				t.Fatalf("create response %s: %v", body, err)
			}
			return session.Id
		case <-time.After(10 * time.Second):
			t.Fatal("no create response")
			return 0
		}
	}
}

func TestUserKeepsLabSelectionDuringCreation(t *testing.T) {
	t.Parallel()
	t.Run("delayed response reuses the named session", func(t *testing.T) {
		t.Parallel()
		checkLabCreation(t, false)
	})
	t.Run("delayed request creates a different session", func(t *testing.T) {
		t.Parallel()
		checkLabCreation(t, true)
	})
}

func checkLabCreation(t *testing.T, delayRequest bool) {
	t.Helper()
	// Given a real local workspace with delayed create responses.
	dir := t.TempDir()
	rt, err := inapp.Start(t.Context(), inapp.Config{DataDir: dir, LabHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	c := &workspaceClient{origin: localWorkspaceTarget, local: rt.Handler()}
	if err := seedLab(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	paused := make(chan chan struct{}, 1)
	c.local = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != botPath("default")+"/sessions" {
			rt.Handler().ServeHTTP(w, r)
			return
		}
		if !delayRequest {
			rt.Handler().ServeHTTP(w, r)
		}
		release := make(chan struct{})
		paused <- release
		select {
		case <-release:
			if delayRequest {
				rt.Handler().ServeHTTP(w, r)
			}
		case <-r.Context().Done():
		}
	})
	created := watchLabCreates(t, c)
	a := startMacDesktop(t, func(cx *core.Scope) core.Node { return labView(cx, c, dir) })
	a.WaitFor("text:Ready", 10*time.Second)
	start := func() chan struct{} {
		a.Key("mod+n")
		select {
		case release := <-paused:
			return release
		case <-time.After(10 * time.Second):
			t.Fatal("no create request")
			return nil
		}
	}
	// When the user visits another Main and returns before the response arrives.
	a.Type("id:composer", "keep typing")
	release := start()
	a.Press("role:button Main >> nth=1")
	a.Press("role:button Main >> nth=0")
	a.WaitFor("text:keep typing", 10*time.Second)
	close(release)
	// Then the session is available without taking focus from the current draft.
	first := created()
	row := func(id int64) string { return "id:default" + sessionPath("default", id) }
	details := func(id int64) string { return fmt.Sprintf("text:\"Session %d\"", id) }
	a.WaitFor(row(first), 10*time.Second)
	if v := a.Find("id:composer"); !v.Focused || v.Text != "keep typing" {
		t.Error("late create replaced the current draft or took focus")
	}

	// When the first message refreshes the list during another create.
	a.Press(row(first))
	a.WaitFor(details(first), 10*time.Second)
	a.WaitFor("text:Ready", 10*time.Second)
	release = start()
	a.Type("id:composer", "Name this session")
	a.Key("Return")
	a.WaitFor(row(first)+` >> text:"Name this session"`, 15*time.Second)
	// The create callback closes search even when it selects the same ID.
	a.Key("mod+k")
	a.WaitFor("id:lab-search", 10*time.Second)
	close(release)
	current := created()
	a.WaitForGone("id:lab-search", 10*time.Second)

	// Then only a request that reached the server after the send gets a new ID.
	t.Logf("first session %d, create returned %d", first, current)
	if (current != first) != delayRequest || !a.Exists(details(current)) {
		t.Fatalf("first session %d, create returned %d, wrong ID or selection", first, current)
	}
	checkRow := func(id int64, title string) {
		t.Helper()
		if n := len(a.Query(row(id))); n != 1 {
			t.Errorf("Studio session %d has %d rows, want 1", id, n)
		}
		if !a.Exists(row(id) + fmt.Sprintf(" >> text:%q", title)) {
			t.Errorf("session %d missing title %q", id, title)
		}
	}
	checkRow(first, "Name this session")
	title := "Name this session"
	if delayRequest {
		title = "New session"
		checkRow(current, title)
	}
	if n := len(a.Query(fmt.Sprintf("text:%q", title))); n != 2 {
		t.Errorf("expected %q in the sidebar and title bar, got %d matches", title, n)
	}

	// Verify the next reply in the selected session's real transcript.
	a.WaitFor("text:Ready", 10*time.Second)
	a.Type("id:composer", "follow up")
	a.Key("Return")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var state transcriptState
	found := false
	err = c.readTranscript(ctx, sessionPath("default", current), func(e transcriptEvent) {
		state.apply(e)
		for _, item := range state.live {
			if !state.running && item.Kind == "assistant" && item.Text == "echo: follow up" {
				found = true
				cancel()
			}
		}
	})
	if !found {
		t.Fatalf("session %d did not receive the follow-up: %v", current, err)
	}
}

func TestUserRetriesLabDraft(t *testing.T) {
	t.Parallel()
	// Given an ambiguous outcome for a message with an attachment.
	draft := labDraft{text: "original", files: []api.Attachment{{ID: "one"}}}
	first := draft.message()
	draft.settle(first.Id, draft.revision, context.DeadlineExceeded)
	// When the user retries the same payload and starts a new draft.
	retry := draft.message()
	if retry.Id != first.Id || retry.Attachments == nil || (*retry.Attachments)[0] != "one" {
		t.Fatal("lost retry identity")
	}
	draft.text = "new"
	draft.revision++
	draft.settle(retry.Id, 0, nil)
	// Then a late receipt cannot discard the new draft.
	next := draft.message()
	if next.Text != "new" || next.Id == first.Id || next.Attachments != nil {
		t.Fatalf("next message after retry: text=%q, reused ID=%t, has old attachment=%t", next.Text, next.Id == first.Id, next.Attachments != nil)
	}
}

func TestUserTypesAfterLabAttachmentOnlySend(t *testing.T) {
	t.Parallel()
	// Given a message with only an attachment.
	draft := labDraft{files: []api.Attachment{{ID: "sent"}}}
	input := draft.message()
	// When the next draft is ready before the first receipt.
	draft.text = "next"
	draft.files = append(draft.files, api.Attachment{ID: "unsent"})
	draft.revision++
	draft.settle(input.Id, 0, nil)
	// Then the next request carries only the new attachment.
	next := draft.message()
	if next.Text != "next" || next.Attachments == nil || len(*next.Attachments) != 1 || (*next.Attachments)[0] != "unsent" {
		t.Fatalf("next draft: text=%q files=%v", draft.text, draft.files)
	}
}

func TestUserCannotWriteThroughLabTranscript(t *testing.T) {
	t.Parallel()
	// Given a real local handler behind the transcript resource filter.
	rt, err := inapp.Start(t.Context(), inapp.Config{DataDir: t.TempDir(), LabHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := labResources(rt.Handler())
	// When the page requests a document, a second stream, settings, or a write.
	for _, test := range []struct {
		method, path string
		want         int
	}{
		{"GET", labTranscriptPath, 200}, {"GET", "/api/bots/default/sessions/1/events", 404}, {"GET", "/api/settings", 404}, {"PUT", "/api/bots/default", 404}, {"POST", "/api/bots/default/uploads/123", 405},
	} {
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, httptest.NewRequestWithContext(t.Context(), test.method, test.path, nil))
		// Then only the document is available.
		if out.Code != test.want {
			t.Errorf("%s %s: %d", test.method, test.path, out.Code)
		}
	}
}

func TestUserCannotLaunchLabOutsideFreshWorkspace(t *testing.T) {
	t.Parallel()
	// Given a disposable bundle and a test-only root.
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "dex-lab-fixture")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	id := labPrefix + "native.fixture"
	exe := filepath.Join(root, "Dex.app/Contents/MacOS/Dex")
	env := map[string]string{"HOME": "home", "CFFIXED_USER_HOME": "home", "TMPDIR": "tmp", "DEX_DATA_DIR": "data", "XDG_CACHE_HOME": "cache", "CODEX_HOME": "home/.codex", "CLAUDE_CONFIG_DIR": "home/.claude", "PI_CODING_AGENT_DIR": "home/.pi/agent"}
	getenv := func(k string) string { return filepath.Join(root, env[k]) }
	claim := func() error { return claimLab(parent, root, id, "native", exe, getenv) }
	marker := filepath.Join(root, "ready-"+id)
	// When the marker is missing, the data path escapes, or the bundle is wrong.
	if claim() == nil {
		t.Fatal("accepted missing marker")
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	env["DEX_DATA_DIR"] = "../outside"
	if claim() == nil {
		t.Fatal("accepted data path outside lab")
	}
	env["DEX_DATA_DIR"] = "data"
	if claimLab(parent, root, "io.recally.dex", "native", exe, getenv) == nil || claimLab(parent, root, id, "native", filepath.Join(parent, "Dex"), getenv) == nil {
		t.Fatal("accepted another app")
	}
	// Then only the correct bundle can start, exactly once.
	if err := claim(); err != nil {
		t.Fatal(err)
	}
	if claim() == nil {
		t.Fatal("accepted second launch")
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	if claim() == nil {
		t.Fatal("reused a populated lab")
	}
}
