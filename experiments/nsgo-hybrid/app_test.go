package main

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/vaayne/dex/experiments/nsgo-hybrid/board"
)

func TestParseAndFormatRoute(t *testing.T) {
	cases := []struct {
		raw  string
		want appRoute
		fmt  string
	}{
		{"", appRoute{kind: routeChat}, "/"},
		{"/", appRoute{kind: routeChat}, "/"},
		{"/board", appRoute{kind: routeBoard}, "/board"},
		{"/board/DEX-1", appRoute{kind: routeBoard}, "/board"},
		{"/b/default", appRoute{kind: routeChat, botID: "default"}, "/b/default"},
		{"/b/alpha/s/42", appRoute{kind: routeChat, botID: "alpha", sessionID: 42}, "/b/alpha/s/42"},
	}
	for _, tc := range cases {
		got := parseRoute(tc.raw)
		if got != tc.want {
			t.Errorf("parseRoute(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
		if formatted := formatRoute(got); formatted != tc.fmt {
			t.Errorf("formatRoute(%+v) = %q, want %q", got, formatted, tc.fmt)
		}
	}
}

func TestTranscriptStateReducer(t *testing.T) {
	var s transcriptState
	if !s.apply("snapshot", jsontext.Value(`{"running":true,"runTarget":"r1","items":[{"id":"u1","kind":"user","text":"hi"}]}`)) {
		t.Fatal("snapshot apply failed")
	}
	if len(s.live) != 1 || !s.running || s.runTarget != "r1" {
		t.Fatalf("unexpected snapshot state: %+v", s)
	}
	if !s.apply("item", jsontext.Value(`{"item":{"id":"a1","kind":"assistant","text":"hel"}}`)) {
		t.Fatal("item apply failed")
	}
	if !s.apply("append", jsontext.Value(`{"id":"a1","text":"lo"}`)) {
		t.Fatal("append apply failed")
	}
	if s.live[1].Text != "hello" {
		t.Fatalf("expected appended text 'hello', got %q", s.live[1].Text)
	}
	if string(s.live[1].Raw) != `{"id":"a1","kind":"assistant","text":"hello"}` {
		t.Fatalf("expected updated raw JSON, got %s", string(s.live[1].Raw))
	}
	if !s.apply("run", jsontext.Value(`{"running":false,"runTarget":"r1"}`)) {
		t.Fatal("run apply failed")
	}
	if s.running || s.runTarget != "" {
		t.Fatalf("expected run cleared, got running=%v target=%q", s.running, s.runTarget)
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
