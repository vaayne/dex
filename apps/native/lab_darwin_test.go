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
	a := startMacDesktop(t, func(cx *core.Scope) core.Node {
		return labView(cx, &workspaceClient{origin: localWorkspaceTarget, local: rt.Handler()}, dir)
	})
	// When the user changes sessions and searches for Main.
	a.WaitFor("id:composer", 10*time.Second)
	a.WaitFor("text:Ready", 10*time.Second)
	a.Type("id:composer", "保留草稿")
	a.Key("mod+n")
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
		{"Settings", "", "22:00-06:00"}, {"Edit bot", "Dex", "Renamed"},
	} {
		edit := func(want string) {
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
	// When the user selects the child from its parent's search group and drops a file.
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
	if draft.text != "new" || draft.message().Id == first.Id {
		t.Fatal("receipt discarded new draft")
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
