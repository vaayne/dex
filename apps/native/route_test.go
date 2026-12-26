package main

import "testing"

func TestParseAndFormatRoute(t *testing.T) {
	t.Parallel()
	cases := []struct {
		input   string
		want    appRoute
		canon   string
		tabRoot bool
	}{
		{
			input: "/",
			want:  appRoute{kind: routeChat},
			canon: "/",
		},
		{
			input:   "/bots",
			want:    appRoute{kind: routeBots},
			canon:   "/bots",
			tabRoot: true,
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
			input:   "/board",
			want:    appRoute{kind: routeWebPassthrough, rawPath: "/board"},
			canon:   "/board",
			tabRoot: true,
		},
		{
			input:   "/board?bot=alpha&task=T-42",
			want:    appRoute{kind: routeWebPassthrough, rawPath: "/board?bot=alpha&task=T-42"},
			canon:   "/board?bot=alpha&task=T-42",
			tabRoot: true,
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
			input:   "/integrations",
			want:    appRoute{kind: routeWebPassthrough, rawPath: "/integrations"},
			canon:   "/integrations",
			tabRoot: true,
		},
		{
			input:   "/settings",
			want:    appRoute{kind: routeSettingsIndex},
			canon:   "/settings",
			tabRoot: true,
		},
		{
			input: "/settings/general",
			want:  appRoute{kind: routeSettingsGeneral},
			canon: "/settings/general",
		},
		{
			input: "/settings/prompts",
			want:  appRoute{kind: routeSettingsPrompts},
			canon: "/settings/prompts",
		},
		{
			input: "/settings/about",
			want:  appRoute{kind: routeSettingsAbout},
			canon: "/settings/about",
		},
		{
			input: "/settings/providers",
			want:  appRoute{kind: routeSettingsProviders},
			canon: "/settings/providers",
		},
		{
			input: "/settings/runners",
			want:  appRoute{kind: routeSettingsRunners},
			canon: "/settings/runners",
		},
		{
			input: "/settings/runners?desktop=local",
			want:  appRoute{kind: routeWebPassthrough, rawPath: "/settings/runners?desktop=local"},
			canon: "/settings/runners?desktop=local",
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
			input:   "/settings/secrets",
			want:    appRoute{kind: routeWebPassthrough, rawPath: "/integrations?section=secrets"},
			canon:   "/integrations?section=secrets",
			tabRoot: true,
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
		if gotTab := isMobileTabRoot(got); gotTab != tc.tabRoot {
			t.Errorf("isMobileTabRoot(parseRoute(%q)) = %v, want %v", tc.input, gotTab, tc.tabRoot)
		}
	}
}
