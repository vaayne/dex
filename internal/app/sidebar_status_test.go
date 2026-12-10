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

	// Then the Board shows it as running, with the time the turn started.
	eventually(t, "running Session on Board", func() (bool, any) {
		s := d.boardSession(t, id)
		return s != nil && s.State == api.BoardAttentionSessionStateRunning && s.Since != nil, s
	})

	// When the Owner stops it, then it leaves the Board: a stopped turn has no result to read.
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/abort", id), nil, nil)
	d.awaitIdle(t, id)
	eventually(t, "stopped Session leaves Board", func() (bool, any) {
		s := d.boardSession(t, id)
		return s == nil, s
	})
}
