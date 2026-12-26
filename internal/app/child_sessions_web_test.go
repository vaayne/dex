package app_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
)

// The tests in this file read child sessions through the HTTP API that the web UI uses.

type webSession struct {
	ID       int64  `json:"id"`
	Channel  string `json:"channel"`
	Busy     bool   `json:"busy"`
	ParentID *int64 `json:"parentId"`

	// The list sets the activity fields while a session is busy.
	LastActivityAt *int64 `json:"lastActivityAt"`
	ToolStartedAt  *int64 `json:"toolStartedAt"`
}

func (d *dex) listWebSessions(t *testing.T) map[int64]webSession {
	t.Helper()
	var list struct {
		Sessions []webSession `json:"sessions"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
	out := map[int64]webSession{}
	for _, c := range list.Sessions {
		out[c.ID] = c
	}
	return out
}

func TestUserOpensTheChildSessionOfAResultLink(t *testing.T) {
	t.Parallel()
	// Given a parent session whose child session has answered once.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := taskResultDB(t, dir)
	parent := newParent(t, d)
	child := spawnChild(t, d, parent, "Linked", "echo linked", "echo")
	turn := waitDoneChildTurns(t, conn, child.conversation(t), 1)[0].id
	waitResults(t, conn, parent, 1)

	// When the web reads the result mark, it can open the canonical child Session URL.
	d.watch(t, parent).until(t, "linked child result", func(tr *transcript) bool {
		for _, it := range tr.items {
			if it.Kind == "session_result" && it.ID == "result:"+turn {
				return it.ChildSessionID == child.conversation(t)
			}
		}
		return false
	})
	var opened webSession
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", child.conversation(t)), nil, &opened)

	// Then it gets the child session, which is writable and names its parent.
	if opened.ID != child.conversation(t) || opened.ParentID == nil || *opened.ParentID != parent || opened.Channel != "web" {
		t.Fatalf("turn %s opened %+v; child=%+v parent=%d", turn, opened, child, parent)
	}
	// And the session list carries the same parent link.
	if listed := d.listWebSessions(t)[opened.ID]; listed.ParentID == nil || *listed.ParentID != parent {
		t.Fatalf("listed child: %+v", listed)
	}

	// And another Bot cannot open the child at its own Session URL.
	var other apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "B", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}, &other, http.StatusCreated)
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/%s/sessions/%d", other.ID, opened.ID), nil, nil, http.StatusNotFound)
}

func TestUserParentStopKeepsChildInputQueuedBehindAUserRun(t *testing.T) {
	t.Parallel()
	// Given a child that runs a turn of the user, with a parent input queued behind it.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := taskResultDB(t, dir)
	parent := newParent(t, d)
	child := spawnChild(t, d, parent, "Mixed origins", "echo initial", "bash")
	waitResults(t, conn, parent, 1)
	d.send(t, child.conversation(t), taskGate(t, dir, "user-active"))
	waitTaskFile(t, filepath.Join(dir, "user-active.pid"))
	var ref childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_send", map[string]any{"id": child.ID, "message": "echo parent queued"}), &ref)
	// When the user stops the parent session.
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", parent), nil, nil)
	releaseResultGate(t, dir, "user-active")
	// Then both child inputs finish, and the delegated answer still reaches the parent.
	turns := waitChildTurnsEnded(t, conn, child.conversation(t), 3)
	if turns[1].status != "done" {
		t.Fatalf("parent Stop aborted the run of the user because a parent input was queued: %+v", turns)
	}
	if turns[2].status != "done" {
		t.Fatalf("parent Stop withdrew the queued child input: %+v", turns[2])
	}
	rows := waitResults(t, conn, parent, 2)
	if got := resultBody(t, rows[1].content)["answer"]; got != "bash: parent queued" {
		t.Fatalf("child answer after parent Stop: %v", got)
	}
}

func TestUserSeesBusyChildActivityInTheSessionList(t *testing.T) {
	t.Parallel()
	// Given a child session that runs a gated shell.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	conn := taskResultDB(t, dir)
	parent := newParent(t, d)
	child := spawnChild(t, d, parent, "Busy", taskGate(t, dir, "busy"), "bash")
	waitTaskFile(t, filepath.Join(dir, "busy.pid"))

	// When the web lists the sessions, then the busy child has a parent and the engine's activity,
	// which the stalled hint reads, while the idle parent has no activity in the same snapshot.
	var listed, idle webSession
	eventually(t, "busy child activity and idle parent", func() (bool, any) {
		sessions := d.listWebSessions(t)
		var childOK, parentOK bool
		listed, childOK = sessions[child.conversation(t)]
		idle, parentOK = sessions[parent]
		childBusy := childOK && listed.Busy && listed.LastActivityAt != nil && listed.ToolStartedAt != nil
		parentIdle := parentOK && !idle.Busy && idle.LastActivityAt == nil && idle.ToolStartedAt == nil
		return childBusy && parentIdle, fmt.Sprintf("childOK=%v child=%+v parentOK=%v parent=%+v", childOK, listed, parentOK, idle)
	})
	if listed.ParentID == nil || *listed.ParentID != parent {
		t.Fatalf("busy child: %+v", listed)
	}

	// And an idle child has none after its run ends.
	releaseResultGate(t, dir, "busy")
	waitResults(t, conn, parent, 1)
	eventually(t, "idle child", func() (bool, any) {
		done, ok := d.listWebSessions(t)[child.conversation(t)]
		return ok && !done.Busy && done.LastActivityAt == nil && done.ToolStartedAt == nil, fmt.Sprintf("ok=%v %+v", ok, done)
	})
}

func TestUserAnswersQuestionInDelegatedSession(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	parent := newParent(t, d)
	child := spawnChild(t, d, parent, "Question", askJSON, "tool")
	id := child.conversation(t)
	q := d.awaitQuestion(t, id, "open")
	d.answer(t, parent, q.ID, q.Options[0], http.StatusConflict)
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": "faux", "modelId": "echo"}, nil)
	d.answer(t, id, q.ID, q.Options[0], http.StatusAccepted)
	d.watch(t, id).until(t, "answer processed", answeredWith("echo: Answer to: "+q.Text+"\n"+q.Options[0]))
	d.awaitNoQuestion(t, id)
}
