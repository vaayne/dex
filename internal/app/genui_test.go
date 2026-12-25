package app_test

import (
	"encoding/json/v2"
	"os"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/session"
)

const genUIRef = "builtin/dex/references/genui.md"

func assertGenUIReference(t *testing.T, answer string) {
	t.Helper()
	body, err := os.ReadFile("../engine/" + genUIRef)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(answer) != strings.TrimSpace(string(body)) {
		t.Fatalf("incomplete reference: got %d bytes, file has %d", len(answer), len(body))
	}
	for _, want := range []string{"Metric", "reply", "```spec", "empty result", "missing metric", "only on explicit request",
		"In Dex chat (including Child), prefer GenUI when it makes the answer clearer", "even if the user did not ask for it",
		"do not limit it to preset categories", "Read this reference before using `spec`",
		"Follow the requested format and use Markdown in external messaging apps", "Simple answers and copyable content can stay Markdown when that fits better",
		"Component hints: Card, Stack, Heading, Text, Tabs, Table, Alert, Grid, and stateful Input/Select/Switch with visible",
		"technical explanations, architecture comparisons, or conditional/state changes",
		"Use `ask_user` for blocking decisions only when this input permits questions",
	} {
		if !strings.Contains(answer, want) {
			t.Errorf("reference missing %q: %.400s", want, answer)
		}
	}
	for _, forbidden := range []string{"genui_catalog", "sample data", "Never leave arrays empty", "Never leave data empty", "read before using `spec` for comparisons", "Reply in plain text",
		"proactively prefer GenUI", "Read this reference on demand before using `spec`", "respect explicit user format requests"} {
		if strings.Contains(answer, forbidden) {
			t.Errorf("unexpected instruction %q", forbidden)
		}
	}
}

func TestChannelTurnKeepsToolPrefixStableAndAddsChannelGuidance(t *testing.T) {
	t.Parallel()

	// Given a Dex Main session paired with Telegram.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	main := d.mainSession(t)
	w := d.watch(t, main)

	// When the user switches between Web and Telegram turns using tool-names.
	d.setModel(t, "tool-names")
	d.send(t, main, "web tools")
	w.until(t, "web tool-names reply", answeredWith("skill_read"))
	webTools := w.tr.items[len(w.tr.items)-1].Text

	f.message(1, 42, 7, "tg tools")
	tgTools := f.next(t).Text
	// Then the exposed tool prefix stays identical across Web and Channel turns for prompt caching.
	if tgTools != webTools {
		t.Fatalf("tool list changed between Web and Telegram turns:\nweb: %s\ntg:  %s", webTools, tgTools)
	}

	// And external IM channels still require Markdown replies.
	suffix := session.ChannelReplySuffix
	for _, want := range []string{"external IM", "Reply in plain Markdown"} {
		if !strings.Contains(suffix, want) {
			t.Errorf("channel reply suffix missing %q: %q", want, suffix)
		}
	}

	// And the system prompt Dex guide stays identical across Web and Channel turns as well.
	d.setModel(t, "section")
	d.send(t, main, "dex-guide")
	w.until(t, "web section reply", answeredWith("genui.md"))
	webSection := w.tr.items[len(w.tr.items)-1].Text
	assertDexGuide(t, webSection)
	beforeTGSection := len(w.tr.items)
	f.message(2, 42, 7, "dex-guide")
	_ = f.next(t)
	w.until(t, "telegram section reply in transcript", func(tr *transcript) bool {
		return !tr.running && len(tr.items) > beforeTGSection && tr.items[len(tr.items)-1].Kind == "assistant"
	})
	tgSection := w.tr.items[len(w.tr.items)-1].Text
	if tgSection != webSection {
		t.Fatalf("system prompt Dex guide changed between Web and Telegram turns:\nweb: %s\ntg:  %s", webSection, tgSection)
	}

	// When the user sends a Telegram message and then a Web message using context.
	d.setModel(t, "context")
	beforeTGContext := len(w.tr.items)
	f.message(3, 42, 7, "status update")
	_ = f.next(t)
	w.until(t, "telegram context reply in transcript", func(tr *transcript) bool {
		return !tr.running && len(tr.items) > beforeTGContext && tr.items[len(tr.items)-1].Kind == "assistant"
	})
	tgContext := w.tr.items[len(w.tr.items)-1].Text
	var tgUsers []string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(tgContext, "context: ")), &tgUsers); err != nil {
		t.Fatalf("decode telegram context %q: %v", tgContext, err)
	}
	if len(tgUsers) == 0 || tgUsers[len(tgUsers)-1] != "status update"+session.ChannelReplySuffix {
		t.Fatalf("telegram turn model input = %q, want suffix %q", tgUsers, session.ChannelReplySuffix)
	}

	d.send(t, main, "web check")
	w.until(t, "web context reply", answeredWith("web check"))
	webContext := w.tr.items[len(w.tr.items)-1].Text
	var webUsers []string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(webContext, "context: ")), &webUsers); err != nil {
		t.Fatalf("decode web context %q: %v", webContext, err)
	}
	if len(webUsers) == 0 || webUsers[len(webUsers)-1] != "web check" {
		t.Fatalf("web turn model input = %q, want plain %q", webUsers, "web check")
	}

	// And the stored transcript message for the Telegram turn stays clean without the model suffix.
	foundClean := false
	for _, it := range w.tr.items {
		if it.Kind == "user" && it.Text == "status update" {
			foundClean = true
		}
		if it.Kind == "user" && strings.Contains(it.Text, session.ChannelReplySuffix) {
			t.Fatalf("channel model suffix leaked into stored user item: %q", it.Text)
		}
	}
	if !foundClean {
		t.Fatalf("stored clean telegram user message not found in transcript: %+v", w.tr.items)
	}
}
