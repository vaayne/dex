package main

import "testing"

func TestParseAndFormatRoute(t *testing.T) {
	t.Parallel()
	cases := []struct {
		input string
		want  appRoute
		canon string
	}{
		{
			input: "/",
			want:  appRoute{kind: routeChat},
			canon: "/",
		},
		{
			input: "/b/default",
			want:  appRoute{kind: routeChat, botID: "default"},
			canon: "/b/default",
		},
		{
			input: "/b/coder/s/42",
			want:  appRoute{kind: routeChat, botID: "coder", sessionID: 42},
			canon: "/b/coder/s/42",
		},
		{
			input: "/b/coder/event/9",
			want:  appRoute{kind: routeChat, botID: "coder", sessionID: 9, isEventSes: true},
			canon: "/b/coder/event/9",
		},
		{
			input: "/board",
			want:  appRoute{kind: routeBoard},
			canon: "/board",
		},
		{
			input: "/board/T-42",
			want:  appRoute{kind: routeTaskDetail, taskKey: "T-42"},
			canon: "/board/T-42",
		},
		{
			input: "/tasks/T-42",
			want:  appRoute{kind: routeTaskDetail, taskKey: "T-42"},
			canon: "/board/T-42",
		},
		{
			input: "/settings",
			want:  appRoute{kind: routeSettings},
			canon: "/settings",
		},
		{
			input: "/settings/general",
			want:  appRoute{kind: routeSettings},
			canon: "/settings",
		},
		{
			input: "/settings/providers",
			want:  appRoute{kind: routeWebPassthrough, rawPath: "/settings/providers"},
			canon: "/settings/providers",
		},
		{
			input: "/artifacts?artifact=abc&version=2",
			want:  appRoute{kind: routeWebPassthrough, rawPath: "/artifacts?artifact=abc&version=2"},
			canon: "/artifacts?artifact=abc&version=2",
		},
		{
			input: "/b/default/bot",
			want:  appRoute{kind: routeWebPassthrough, botID: "default", rawPath: "/b/default/bot"},
			canon: "/b/default/bot",
		},
		{
			input: "/b/coder/skills",
			want:  appRoute{kind: routeWebPassthrough, botID: "coder", rawPath: "/b/coder/integrations?section=skills"},
			canon: "/b/coder/integrations?section=skills",
		},
		{
			input: "/settings/secrets",
			want:  appRoute{kind: routeWebPassthrough, rawPath: "/integrations?section=secrets"},
			canon: "/integrations?section=secrets",
		},
	}

	for _, tc := range cases {
		got := parseRoute(tc.input)
		if got != tc.want {
			t.Errorf("parseRoute(%q) = %+v, want %+v", tc.input, got, tc.want)
		}
		if formatted := formatRoute(got); formatted != tc.canon {
			t.Errorf("formatRoute(parseRoute(%q)) = %q, want %q", tc.input, formatted, tc.canon)
		}
	}
}
