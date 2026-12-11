package app_test

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"
	"uuid"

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

func TestUserGetsFiveRecentWorkSessionsPerBot(t *testing.T) {
	t.Parallel()
	// Given six read Sessions, with new work in the oldest one.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	var ids []int64
	for range 6 {
		id := d.newSessionWithMessage(t, "hello")
		d.awaitIdle(t, id)
		d.markSeen(t, id)
		ids = append(ids, id)
	}
	d.send(t, ids[0], "more recent work")
	d.awaitIdle(t, ids[0])
	d.markSeen(t, ids[0])

	// Also exercise a newer Main, an unread result, an archived result, a blank Session,
	// a dedicated Automation run, and a child that is listed by both Bots.
	main := d.mainSession(t)
	d.send(t, main, "main input")
	d.awaitIdle(t, main)
	d.markSeen(t, main)
	unread := d.newSessionWithMessage(t, "unread")
	d.awaitIdle(t, unread)
	archived := d.newSessionWithMessage(t, "archived")
	d.awaitIdle(t, archived)
	d.archive(t, http.MethodPut, archived, http.StatusOK)
	d.newSession(t)
	a := d.createAutomation(t, "Recent test", "automation work", "new", map[string]any{
		"kind": "once", "at": time.Now().Add(time.Hour).UnixMilli(),
	})
	run := d.runNow(t, a.ID)
	var automationID int64
	eventually(t, "automation session ended", func() (bool, any) {
		runs := d.runs(t, a.ID)
		result := runs[0]
		automationID = result.SessionID
		return result.ID == run.ID && result.SessionID > 0 && result.Status == "failed", runs
	})
	var other apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Recent owner", "provider": "faux", "modelId": "echo"}, &other, http.StatusCreated)
	var child childRef
	toolJSON(t, callSessionTool(t, d, unread, "session_new", map[string]any{"bot": other.ID, "title": "Another Bot's work", "message": "hello"}), &child)
	childID := child.conversation(t)

	// Then unread work stays on the list, and a background child does not enter either Bot's list.
	want := map[string][]int64{"default": {unread, ids[0], ids[5], ids[4], ids[3]}}
	d.expectRecentWork(t, want)

	// Seen and a directed Automation change status/activity but do not move older work.
	d.markSeen(t, unread)
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, boundRoutine(ids[1], "background work"), &routine, http.StatusCreated)
	bound := d.runNow(t, routine.ID)
	if got := settledRoutine(t, d, routine.ID, bound.ID); got.SessionID != ids[1] {
		t.Fatalf("directed run = %+v, want target %d", got, ids[1])
	}
	d.expectRecentWork(t, want)

	// When the Owner opens the child from history, it enters only its actual Bot's list.
	open := func(bot string, id int64, status int) {
		d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/opened", bot, id), nil, nil, status)
	}
	open("default", childID, http.StatusNotFound)
	open(other.ID, childID, http.StatusNoContent)
	for _, excluded := range []int64{main, archived, automationID} {
		open("default", excluded, http.StatusNoContent)
	}
	want[other.ID] = []int64{childID}
	d.expectRecentWork(t, want)
}

func (d *dex) expectRecentWork(t *testing.T, want map[string][]int64) {
	t.Helper()
	var board api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
	got := make(map[string][]int64)
	for _, item := range board.Recent {
		got[item.BotId] = append(got[item.BotId], item.Id)
	}
	if !maps.EqualFunc(got, want, slices.Equal[[]int64]) {
		t.Fatalf("recent work by Bot = %v, want %v", got, want)
	}
}

func TestUserMovesAStoppedSessionToTheTopWhenTheyContinue(t *testing.T) {
	t.Parallel()
	// Given a stopped session that is older than other work.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "bash")
	gate := newGatedRun(t, "run")
	id := d.newSessionWithMessage(t, gate.command)
	gate.waitStarted(t)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", id), nil, nil)
	w := d.watch(t, id)
	w.until(t, "stopped card", func(tr *transcript) bool {
		return !tr.running && lastItem(tr).Failure == "aborted"
	})
	newer := d.newSessionWithMessage(t, "echo newer")
	d.awaitIdle(t, newer)
	d.expectRecentWork(t, map[string][]int64{"default": {newer, id}})

	// When the Owner continues the stopped session, then it moves up with no new input.
	d.must(t, http.MethodPost, continuePath(id), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	d.expectRecentWork(t, map[string][]int64{"default": {id, newer}})
}
