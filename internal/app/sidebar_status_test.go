package app_test

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/api"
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

	var board api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
	if slices.ContainsFunc(board.Recent, func(row api.BoardRecentSession) bool { return row.Id == id }) {
		t.Fatal("a background child appears in the sidebar just because Board needs the Owner")
	}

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

func TestUserKeepsMoreThanFiveEligibleSessionsPerBot(t *testing.T) {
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

	// Also exercise a newer Main, an unread result, a blank Session,
	// a dedicated Automation run, and a child that is listed by both Bots.
	main := d.mainSession(t)
	d.send(t, main, "main input")
	d.awaitIdle(t, main)
	d.markSeen(t, main)
	unread := d.newSessionWithMessage(t, "unread")
	d.awaitIdle(t, unread)
	d.newSession(t)
	a := d.createAutomation(t, "Recent test", "automation work", "new", map[string]any{
		"kind": "once", "at": time.Now().Add(time.Hour).UnixMilli(),
	})
	run := d.runNow(t, a.ID)
	eventually(t, "automation session ended", func() (bool, any) {
		runs := d.runs(t, a.ID)
		result := runs[0]
		return result.ID == run.ID && result.SessionID > 0 && result.Status == "failed", runs
	})
	var other apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Recent owner", "provider": "faux", "modelId": "echo"}, &other, http.StatusCreated)
	var child childRef
	toolJSON(t, callSessionTool(t, d, unread, "session_new", map[string]any{"bot": other.ID, "title": "Another Bot's work", "message": "hello"}), &child)
	childID := child.conversation(t)

	// Then unread work stays on the list, and a background child does not enter either Bot's list.
	want := map[string][]int64{"default": append(slices.Clone(ids), unread)}
	d.expectSidebarCandidates(t, want)

	// Seen and a directed Automation leave an eligible Session in the sidebar.
	d.markSeen(t, unread)
	var before api.Session
	targetPath := fmt.Sprintf("/api/bots/default/sessions/%d", ids[1])
	d.must(t, http.MethodGet, targetPath, nil, &before)
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, boundRoutine(ids[1], "background work"), &routine, http.StatusCreated)
	bound := d.runNow(t, routine.ID)
	if got := settledRoutine(t, d, routine.ID, bound.ID); got.SessionID != ids[1] {
		t.Fatalf("directed run = %+v, want target %d", got, ids[1])
	}
	var after api.Session
	d.must(t, http.MethodGet, targetPath, nil, &after)
	if after.UpdatedAt <= before.UpdatedAt {
		t.Fatalf("directed Automation did not update target activity: before=%d, after=%d", before.UpdatedAt, after.UpdatedAt)
	}
	d.expectSidebarCandidates(t, want)

	// When the Owner sends to the child, it enters only its actual Bot's list.
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", other.ID, childID),
		map[string]string{"id": uuid.NewV7().String(), "text": "Owner follow-up"}, nil, http.StatusAccepted)
	want[other.ID] = []int64{childID}
	d.expectSidebarCandidates(t, want)
}

func (d *dex) expectSidebarCandidates(t *testing.T, want map[string][]int64) {
	t.Helper()
	var board api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
	got := make(map[string][]int64)
	for _, item := range board.Recent {
		got[item.BotId] = append(got[item.BotId], item.Id)
	}
	if !maps.EqualFunc(got, want, func(a, b []int64) bool {
		return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
	}) {
		t.Fatalf("sidebar candidates by Bot = %v, want %v", got, want)
	}
}

func TestUserKeepsOldUnreadWorkUntilTheyMarkItRead(t *testing.T) {
	t.Parallel()
	// Given a saved result older than seven days and an old idle fork with no turns.
	d := startDex(t, t.TempDir(), "")
	old := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	id := sessionFixture(t, d, "chat:old-result", old)
	fork := sessionFixture(t, d, "chat:old-fork", old)
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), "UPDATE sessions SET forked_from = ? WHERE id = ?", id, fork); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO submissions (user_id, id, session_id, content, status, created_at, settled_at, origin, source)
		VALUES ('owner', 'old-result', ?, 'saved input', 'done', ?, ?, 'web', 'user')`, id, old, old); err != nil {
		t.Fatal(err)
	}
	if s := d.boardSession(t, id); s == nil || s.State != api.BoardAttentionSessionStateDone {
		t.Fatalf("old result state = %+v, want done", s)
	}
	d.expectSidebarCandidates(t, map[string][]int64{"default": {id}})

	// When the Owner marks it read, then it leaves the sidebar but stays in history.
	d.markSeen(t, id)
	d.expectSidebarCandidates(t, nil)
	if s := d.boardSession(t, id); s != nil {
		t.Fatalf("read result still on Board: %+v", s)
	}
	var list api.SessionList
	d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
	if len(list.Sessions) != 2 || list.Sessions[0].Id != fork || list.Sessions[1].Id != id || list.Sessions[1].UpdatedAt != old {
		t.Fatalf("mark read changed history or last activity: %+v", list.Sessions)
	}
}

func TestUserSeesAnOldSessionWhileContinueRuns(t *testing.T) {
	t.Parallel()
	// Given an eight-day-old failed Session whose result the Owner has read.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "spawn") // The first attempt fails before running this shell command.
	gate := newGatedRun(t, "continued")
	id := d.newSessionWithMessage(t, gate.command)
	eventually(t, "first attempt failed", func() (bool, any) {
		s := d.boardSession(t, id)
		return s != nil && s.State == api.BoardAttentionSessionStateFailed, s
	})
	old := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), "UPDATE sessions SET created_at = ? WHERE id = ?", old, id); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "UPDATE submissions SET created_at = ?, settled_at = ? WHERE session_id = ?", old, old, id); err != nil {
		t.Fatal(err)
	}
	d.markSeen(t, id)
	d.setModel(t, "bash")
	d.expectSidebarCandidates(t, nil)

	// When the Owner continues from history, listen only to workspace changes, not the transcript.
	observe := func() (*bufio.Scanner, func()) {
		t.Helper()
		stream, closeStream := openTestSSE(t, d, "/api/events/stream")
		if frame := readTestSSE(t, stream); frame != "event: ready\ndata: {}" {
			t.Fatalf("workspace stream ready = %q", frame)
		}
		return stream, closeStream
	}
	wantChange := func(stream *bufio.Scanner, state api.BoardAttentionSessionState) {
		t.Helper()
		for {
			frame := readTestSSE(t, stream)
			payload, ok := strings.CutPrefix(frame, "event: invalidate\ndata: ")
			if !ok {
				t.Fatalf("unexpected workspace frame: %q", frame)
			}
			var event struct {
				Topics []string `json:"topics"`
			}
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(event.Topics, "board") && slices.Contains(event.Topics, "sessions") {
				observed := d.boardSession(t, id)
				if state == "" && observed == nil || observed != nil && observed.State == state {
					return
				}
			}
		}
	}
	stream, disconnect := observe()
	d.must(t, http.MethodPost, continuePath(id), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)
	gate.waitStarted(t)

	// Then the genuinely running Session stays on Board and in navigation, with its receipt start time.
	d.expectSidebarCandidates(t, map[string][]int64{"default": {id}})
	wantChange(stream, api.BoardAttentionSessionStateRunning)
	if s := d.boardSession(t, id); s == nil || !s.Busy || s.Since == nil {
		t.Fatalf("continued Board state = %+v, want busy with receipt start time", s)
	}
	checkList := func(state api.SessionActivityState, busy bool) {
		t.Helper()
		var list api.SessionList
		d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
		for _, s := range list.Sessions {
			if s.Id == id && s.UpdatedAt > old && s.Activity != nil && s.Activity.State == state && s.Busy == busy {
				return
			}
		}
		t.Fatalf("list did not show Session %d as %s (busy=%t): %+v", id, state, busy, list.Sessions)
	}
	checkList(api.SessionActivityStateRunning, true)

	// Once it finishes, the continued receipt produces an unread done result until the Owner sees it.
	disconnect()
	stream, disconnect = observe()
	defer disconnect()
	gate.open()
	wantChange(stream, api.BoardAttentionSessionStateDone)
	d.expectSidebarCandidates(t, map[string][]int64{"default": {id}})
	checkList(api.SessionActivityStateDone, false)
	d.markSeen(t, id)
	wantChange(stream, "")
	checkList(api.SessionActivityStateIdle, false)
}
