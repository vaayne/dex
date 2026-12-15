package server

import (
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/session"
)

func TestUserKeepsIdleWorkThroughTheSevenDayBoundary(t *testing.T) {
	t.Parallel()
	// Given a regular Session whose last input ended, measured at a fixed time.
	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-7 * 24 * time.Hour).UnixMilli()
	c := session.Session{ChannelKey: "chat:work", EndedAt: cutoff - 1}

	// When its last activity reaches exactly 168 hours, then it remains eligible until the next millisecond.
	for _, tt := range []struct {
		label string
		at    int64
		want  bool
	}{
		{"older", cutoff - 1, false},
		{"equal", cutoff, true},
		{"newer", cutoff + 1, true},
	} {
		c.UpdatedAt = tt.at
		if got := sidebarCandidate(c, api.SessionActivityStateIdle, cutoff); got != tt.want {
			t.Errorf("%s idle Session visible = %v, want %v", tt.label, got, tt.want)
		}
	}

	// State, including a run whose stalled display is derived from running, overrides age.
	c.UpdatedAt = cutoff - 1
	for _, state := range []api.SessionActivityState{
		api.SessionActivityStateAttention, api.SessionActivityStateRunning, api.SessionActivityStateQueued,
		api.SessionActivityStateOffline, api.SessionActivityStateDone, api.SessionActivityStateFailed,
	} {
		if !sidebarCandidate(c, state, cutoff) {
			t.Errorf("old Session with state %q is hidden", state)
		}
	}
}

func TestUserAutomationSessionEntersSidebarOnlyAfterOwnerMessage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-7 * 24 * time.Hour).UnixMilli()
	c := session.Session{
		ChannelKey:   "chat:routine",
		AutomationID: "auto-1",
		EndedAt:      cutoff + 1,
		UpdatedAt:    cutoff + 1,
	}

	// Given an Automation Session with no Owner message, it stays out of sidebar Recent.
	if sidebarCandidate(c, api.SessionActivityStateDone, cutoff) {
		t.Fatal("automation session without owner message entered sidebar")
	}

	// When the Owner sends a message in that Session, then it becomes eligible for sidebar Recent.
	c.HasOwnerMessage = true
	if !sidebarCandidate(c, api.SessionActivityStateDone, cutoff) {
		t.Fatal("automation session with owner message did not enter sidebar")
	}
}
