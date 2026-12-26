package main

import (
	"testing"
	"time"

	"github.com/vaayne/dex/internal/apitypes"
)

func TestBotStatusReflectsMainSessionOnly(t *testing.T) {
	t.Parallel()
	now := time.Now().UnixMilli()
	att := &apitypes.BoardAttention{
		Sessions: []apitypes.BoardAttentionSession{
			{BotId: "alpha", Id: 10, Main: false, Busy: true, State: apitypes.BoardAttentionSessionStateAttention},
			{BotId: "alpha", Id: 1, Main: true, Busy: true, State: apitypes.BoardAttentionSessionStateRunning},
			{BotId: "beta", Id: 20, Main: false, Busy: true, State: apitypes.BoardAttentionSessionStateRunning},
			{BotId: "gamma", Id: 30, Main: true, State: apitypes.BoardAttentionSessionStateAttention, Question: &apitypes.BoardAttentionQuestion{Id: "q1"}},
		},
	}
	if got := botStatus("alpha", att, now); got != "working" {
		t.Fatalf("alpha status = %q, want working", got)
	}
	if got := botStatus("beta", att, now); got != "" {
		t.Fatalf("beta status = %q, want empty (child running must not light dot)", got)
	}
	if got := botStatus("gamma", att, now); got != "needs" {
		t.Fatalf("gamma status = %q, want needs", got)
	}
}

func TestAttentionItemsAndProviderErrorCounts(t *testing.T) {
	t.Parallel()
	tasks := []apitypes.BoardAttentionTaskReview{{Key: "T-1"}, {Key: "T-2"}}
	att := &apitypes.BoardAttention{
		Sessions: []apitypes.BoardAttentionSession{
			{BotId: "default", Id: 1, Question: &apitypes.BoardAttentionQuestion{Id: "q1"}},
			{BotId: "default", Id: 2, State: apitypes.BoardAttentionSessionStateDone}, // unread result is not counted
		},
		Automations: []apitypes.BoardAttentionAutomation{
			{BotId: "default", Setup: true},
			{BotId: "default", Setup: false},
		},
		TaskAttention: &tasks,
	}
	held := &heldEventsResponse{Total: 3}
	if got := attentionItemsCount(att, held); got != 7 {
		t.Fatalf("attentionItemsCount = %d, want 7 (1 question + 1 setup + 2 tasks + 3 held)", got)
	}

	errMsg := "invalid key"
	settings := &apitypes.Settings{
		Providers: []apitypes.Provider{
			{Id: "p1", Name: "OK"},
			{Id: "p2", Name: "Broken", Error: &errMsg},
		},
	}
	if got := providerErrorCount(settings); got != 1 {
		t.Fatalf("providerErrorCount = %d, want 1", got)
	}
}

func TestSwitcherViewGroupingTreeAndSearch(t *testing.T) {
	t.Parallel()
	now := time.Now().UnixMilli()
	parentID := int64(10)
	taskKey := "T-42"
	sessions := map[string][]apitypes.Session{
		"default": {
			{Id: 1, Main: true, Title: "Main", UpdatedAt: now},
			{Id: 10, Title: "Parent task", TaskKey: &taskKey, UpdatedAt: now - 120_000, Activity: &apitypes.SessionActivity{State: apitypes.SessionActivityStateIdle}},
			{Id: 11, ParentId: &parentID, Title: "Child worker", Busy: true, UpdatedAt: now - 30_000, Activity: &apitypes.SessionActivity{State: apitypes.SessionActivityStateRunning}},
			{Id: 12, Title: "Quiet archive", UpdatedAt: now - 3600_000, Activity: &apitypes.SessionActivity{State: apitypes.SessionActivityStateIdle}},
		},
	}

	merged := mergeSwitcherSessions([]string{"default"}, sessions)
	if len(merged) != 3 {
		t.Fatalf("merged count = %d, want 3 (Main excluded)", len(merged))
	}

	view := buildSwitcherView(merged, switcherViewOpts{
		NowMs:          now,
		CurrentKey:     "default:12",
		AttentionTasks: map[string]string{"T-42": "in_review"},
	})
	if len(view.Active) != 1 {
		t.Fatalf("active branches = %d, want 1", len(view.Active))
	}
	if view.Active[0].Root.Session.Id != 10 || len(view.Active[0].Descendants) != 1 || view.Active[0].Descendants[0].Session.Id != 11 {
		t.Fatalf("unexpected active tree: root=%d descendants=%d", view.Active[0].Root.Session.Id, len(view.Active[0].Descendants))
	}
	if !view.Active[0].Expanded {
		t.Fatal("active tree should default to expanded")
	}
	if len(view.Recent) != 1 || view.Recent[0].Root.Session.Id != 12 || !view.Recent[0].Expanded {
		t.Fatalf("current recent branch should stay expanded: %+v", view.Recent)
	}

	search := buildSwitcherView(merged, switcherViewOpts{
		Query: "t-42",
		NowMs: now,
	})
	if len(search.Matches) != 1 || search.Matches[0].Session.Id != 10 {
		t.Fatalf("search by taskKey = %+v, want session 10", search.Matches)
	}
}

func TestFormatSwitcherTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.May, 10, 15, 0, 0, 0, time.Local).UnixMilli()
	if got := formatSwitcherTime(now-20_000, now); got != "Now" {
		t.Fatalf("20s ago = %q, want Now", got)
	}
	if got := formatSwitcherTime(now-15*60_000, now); got != "15m" {
		t.Fatalf("15m ago = %q, want 15m", got)
	}
	if got := formatSwitcherTime(now-3*3600_000, now); got != "3h" {
		t.Fatalf("3h ago = %q, want 3h", got)
	}
	yesterday := time.Date(2026, time.May, 9, 10, 0, 0, 0, time.Local).UnixMilli()
	if got := formatSwitcherTime(yesterday, now); got != "Yesterday" {
		t.Fatalf("yesterday = %q, want Yesterday", got)
	}
}
