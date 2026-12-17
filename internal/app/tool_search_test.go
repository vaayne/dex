package app_test

import (
	"strings"
	"testing"
)

func TestUserFindsBuiltInToolsWithoutMCP(t *testing.T) {
	t.Parallel()
	// Given a bot with no MCP servers.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")

	// When the model searches for a built-in tool.
	watch := d.watch(t, d.newSessionWithMessage(t, `tool_search {"query":"memory_search"}`))

	// Then it finds that tool without exposing retired tools.
	for query, name := range map[string]string{"create child session": "session_new", "interrupt child session": "session_stop", "compact context": "session_compact"} {
		w := d.watch(t, d.newSessionWithMessage(t, `tool_search {"query":"`+query+`"}`))
		w.until(t, "natural language search", answeredWith("tool: "))
		if got := w.tr.items[len(w.tr.items)-1].Text; !strings.Contains(got, name+":") {
			t.Errorf("%s missing from %s", name, got)
		}
	}
	watch.until(t, "built-in tool search", answeredWith("memory_search:"))
	for _, name := range []string{"telegram_message", "stay_silent"} {
		watch := d.watch(t, d.newSessionWithMessage(t, `tool_search {"query":"`+name+`"}`))
		watch.until(t, "tool search completed", answeredWith("tool: "))
		if got := watch.tr.items[len(watch.tr.items)-1].Text; strings.Contains(got, "- "+name+":") {
			t.Fatalf("search found a retired tool: %s", got)
		}
	}
}

func TestUserSessionOffersOnlyCoreToolsUpFront(t *testing.T) {
	t.Parallel()
	// Given a Web session with the default extensions.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool-names")

	// When the model lists the tools of its first request.
	watch := d.watch(t, d.newSessionWithMessage(t, "tools"))
	watch.until(t, "tool names", answeredWith("tool_search"))

	// Then only the core tools are offered. Change this list only on purpose: each name costs tokens
	// in every request, and every other tool stays reachable through tool_search.
	want := "artifact_publish,ask_user,automation_report,bash,codemode,edit,monitor_create,notify_user,read,session_compact,session_list,session_new,session_send,session_set_cwd,session_stop,skill_read,tool_search,write"
	if got := watch.tr.items[len(watch.tr.items)-1].Text; got != want {
		t.Fatalf("offered tools:\n got: %s\nwant: %s", got, want)
	}
}
