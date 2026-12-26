package main

import (
	"testing"

	"github.com/vaayne/dex/experiments/nsgo-hybrid/board"
)

func TestParseAndFormatRoute(t *testing.T) {
	cases := []struct {
		raw  string
		want appRoute
		fmt  string
		web  bool
	}{
		{"", appRoute{kind: routeChat}, "/", true},
		{"/", appRoute{kind: routeChat}, "/", true},
		{"/board", appRoute{kind: routeBoard}, "/board", false},
		{"/board/DEX-1", appRoute{kind: routeBoard}, "/board", false},
		{"/settings", appRoute{kind: routeSettings}, "/settings", false},
		{"/tasks/DEX-1", appRoute{kind: routeTaskDetail, taskKey: "DEX-1"}, "/tasks/DEX-1", true},
		{"/b/default", appRoute{kind: routeChat, botID: "default"}, "/b/default", true},
		{"/b/default/bot", appRoute{kind: routeSettings, botID: "default"}, "/settings", false},
		{"/b/alpha/s/42", appRoute{kind: routeChat, botID: "alpha", sessionID: 42}, "/b/alpha/s/42", true},
	}
	for _, tc := range cases {
		got := parseRoute(tc.raw)
		if got != tc.want {
			t.Errorf("parseRoute(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
		if formatted := formatRoute(got); formatted != tc.fmt {
			t.Errorf("formatRoute(%+v) = %q, want %q", got, formatted, tc.fmt)
		}
		if got.isWebSurface() != tc.web {
			t.Errorf("route(%q).isWebSurface() = %v, want %v", tc.raw, got.isWebSurface(), tc.web)
		}
	}
}

func TestBoardGroupTasks(t *testing.T) {
	tasks := []board.Task{
		{Key: "DEX-1", Status: "in_review", AssigneeBotID: "a"},
		{Key: "DEX-2", Status: "in_progress", Blocked: true, AssigneeBotID: "b"},
		{Key: "DEX-3", Status: "in_progress", AssigneeBotID: "a"},
		{Key: "DEX-4", Status: "done", AssigneeBotID: "a"},
	}
	all := board.GroupTasks(tasks, "")
	if len(all.NeedsYou) != 2 || len(all.Active) != 1 || len(all.Done) != 1 {
		t.Fatalf("unexpected all groups: %+v", all)
	}
	filtered := board.GroupTasks(tasks, "a")
	if len(filtered.NeedsYou) != 1 || len(filtered.Active) != 1 || len(filtered.Done) != 1 {
		t.Fatalf("unexpected filtered groups: %+v", filtered)
	}
}
