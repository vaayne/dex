package app_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

// boardSession is the Board entry of sessionID, or nil when the Board leaves it out.
func (d *dex) boardSession(t *testing.T, sessionID int64) *api.BoardAttentionSession {
	t.Helper()
	var attention api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &attention)
	for _, s := range attention.Sessions {
		if s.Id == sessionID {
			return &s
		}
	}
	return nil
}

func (d *dex) markSeen(t *testing.T, sessionID int64) {
	t.Helper()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/seen", sessionID), nil, nil, http.StatusNoContent)
}

func TestUserSeesTheSameSessionStateInBoardAndNavigation(t *testing.T) {
	t.Parallel()
	// Given an unread result and a Main session with no turns.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	id := d.newSessionWithMessage(t, "hello")
	d.awaitIdle(t, id)

	// Then Main is idle, and the list has the same result and time as Board.
	var main map[string]any
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	if got, _ := main["activity"].(map[string]any); got["state"] != "idle" {
		t.Errorf("Main activity = %v, want idle", got)
	}
	readActivity := func() map[string]any {
		var list struct {
			Sessions []map[string]any `json:"sessions"`
		}
		d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
		for _, s := range list.Sessions {
			if s["id"] == float64(id) {
				a, _ := s["activity"].(map[string]any)
				return a
			}
		}
		t.Fatalf("Session %d missing from list", id)
		return nil
	}
	board := d.boardSession(t, id)
	if board == nil || board.Since == nil {
		t.Fatalf("Board result has no time: %+v", board)
	}
	if got := readActivity(); got["state"] != "done" || got["since"] != float64(*board.Since) {
		t.Errorf("list activity = %v, want done since %d", got, *board.Since)
	}

	// When the Owner reads it, the list shows idle and Board leaves it out.
	d.markSeen(t, id)
	if got := readActivity(); got["state"] != "idle" || got["since"] != nil {
		t.Errorf("seen list activity = %v, want idle with no time", got)
	}
	if d.boardSession(t, id) != nil {
		t.Error("seen result still on Board")
	}
}

func TestUserSeesAFinishedSessionUntilTheyOpenIt(t *testing.T) {
	t.Parallel()
	// Given a Session whose turn ran and ended.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	id := d.newSessionWithMessage(t, "hello")
	d.awaitIdle(t, id)

	// Then the Board keeps it as an unread result, with the time it ended.
	eventually(t, "unread result on Board", func() (bool, any) {
		s := d.boardSession(t, id)
		return s != nil && s.State == api.BoardAttentionSessionStateDone && s.Since != nil && !s.Busy, s
	})

	// When the Owner opens it, then it leaves the Board. Opening it again changes nothing.
	d.markSeen(t, id)
	if s := d.boardSession(t, id); s != nil {
		t.Fatalf("seen Session still on Board: %+v", s)
	}
	d.markSeen(t, id)

	// When a new turn ends, then the Session is unread again.
	d.send(t, id, "again")
	eventually(t, "new result on Board", func() (bool, any) {
		s := d.boardSession(t, id)
		return s != nil && s.State == api.BoardAttentionSessionStateDone, s
	})
}

func TestUserSeesARunningSessionAndNoResultAfterStoppingIt(t *testing.T) {
	t.Parallel()
	// Given a Session whose tool runs until the test opens its gate.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	gate := t.TempDir()
	id := d.newSessionWithMessage(t, `bash {"command":"deadline=$((SECONDS+30)); while test -d '`+gate+`'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done"}`)

	// Then Board observes its running tool without an open transcript.
	eventually(t, "running Session on Board", func() (bool, any) {
		s := d.boardSession(t, id)
		return s != nil && s.State == api.BoardAttentionSessionStateRunning && s.Since != nil && s.ToolStartedAt != nil && s.StalledAt != nil, s
	})

	// When the Owner stops it, then it leaves the Board: a stopped turn has no result to read.
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", id), nil, nil)
	d.awaitIdle(t, id)
	eventually(t, "stopped Session leaves Board", func() (bool, any) {
		s := d.boardSession(t, id)
		return s == nil, s
	})
}

func TestUserSeesTheQuestionStateOfACrossBotSession(t *testing.T) {
	t.Parallel()
	// Given a child that asks the Owner a question on another Bot.
	d := startDex(t, t.TempDir(), "")
	parent := newParent(t, d)
	var other apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other", "provider": "faux", "modelId": "tool"}, &other, http.StatusCreated)
	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{"bot": other.ID, "title": "Needs a decision", "message": askJSON}), &child)
	id := child.conversation(t)
	eventually(t, "child on Board waits for the Owner", func() (bool, any) {
		s := d.boardSession(t, id)
		return s != nil && s.BotId == other.ID && s.State == api.BoardAttentionSessionStateAttention, s
	})

	// When the Owner checks either Bot's list, both show the same attention state.
	for _, botID := range []string{"default", other.ID} {
		var list api.SessionList
		d.must(t, http.MethodGet, "/api/bots/"+botID+"/sessions", nil, &list)
		var state api.SessionActivityState
		for _, s := range list.Sessions {
			if s.Id == id && s.Activity != nil {
				state = s.Activity.State
			}
		}
		if state != api.SessionActivityStateAttention {
			t.Errorf("Bot %s shows child state %q, want attention", botID, state)
		}
	}
}
