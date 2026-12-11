package app_test

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/session"
)

func TestUserReadsGenerativeUICatalogInInteractiveSession(t *testing.T) {
	t.Parallel()

	// Given a Dex workspace with an interactive Web session.
	d := startDex(t, t.TempDir(), "")
	sessionID := d.newSession(t).ID

	// When the session calls genui_catalog.
	answer := taskTool(t, d, sessionID, "genui_catalog", map[string]any{})

	// Then it returns the generated json-render catalog reference and rules.
	for _, want := range []string{"Dex Generative UI catalog reference", "Card", "Metric", "reply", "```spec"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("genui_catalog response missing %q:\n%s", want, answer)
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

	// And the system prompt genui section stays identical across Web and Channel turns as well.
	d.setModel(t, "section")
	d.send(t, main, "genui")
	w.until(t, "web section reply", answeredWith("builtin/dex/references/genui.md"))
	webSection := w.tr.items[len(w.tr.items)-1].Text
	beforeTGSection := len(w.tr.items)
	f.message(2, 42, 7, "genui")
	_ = f.next(t)
	w.until(t, "telegram section reply in transcript", func(tr *transcript) bool {
		return !tr.running && len(tr.items) > beforeTGSection && tr.items[len(tr.items)-1].Kind == "assistant"
	})
	tgSection := w.tr.items[len(w.tr.items)-1].Text
	if tgSection != webSection {
		t.Fatalf("system prompt genui section changed between Web and Telegram turns:\nweb: %s\ntg:  %s", webSection, tgSection)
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
