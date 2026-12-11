package app_test

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
)

func (d *dex) setContextWindow(t *testing.T, tokens any) {
	t.Helper()
	d.must(t, http.MethodPut, "/api/settings/context-window", map[string]any{"contextWindow": tokens}, nil, http.StatusNoContent)
}

func TestUserLimitsContextWindowGloballyAndByBot(t *testing.T) {
	t.Parallel()
	// Given a session running the same model that a second bot will use.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "window")
	sessionID := d.newSession(t).ID
	w := d.watch(t, sessionID)
	check := func(label string, want int) {
		t.Helper()
		d.send(t, sessionID, label)
		w.until(t, label, answered(fmt.Sprintf("%s: %d", label, want)))
		d.waitSettled(t, sessionID)
	}
	check("native window", 128000)

	// When the global cap changes, the already-open session inherits the new value.
	d.setContextWindow(t, 94000)
	check("first inherited cap", 94000)
	d.setContextWindow(t, 72000)
	check("changed inherited cap", 72000)

	// An explicit override wins even when it is higher than the global cap.
	update := func(name string, fields map[string]any) {
		t.Helper()
		body := map[string]any{"name": name, "provider": "faux", "modelId": "window", "thinkingLevel": "off"}
		maps.Copy(body, fields)
		d.must(t, http.MethodPut, "/api/bots/default", body, nil)
	}
	update("Dex", map[string]any{"contextWindow": 86000})
	check("explicit cap", 86000)
	update("Renamed Dex", nil)
	check("kept after rename", 86000)
	d.setContextWindow(t, 98000)
	check("kept after global change", 86000)

	// A new bot does not copy the default bot's override, and limiting one bot leaves the shared model alone.
	var other api.Bot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other"}, &other, http.StatusCreated)
	var main sessionListItem
	path := "/api/bots/" + other.ID + "/sessions"
	d.must(t, http.MethodGet, path+"/main", nil, &main)
	path = fmt.Sprintf("%s/%d", path, main.ID)
	ow := d.watchPath(t, path+"/events")
	d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "other bot"}, nil, http.StatusAccepted)
	ow.until(t, "other bot inherits globally", answered("other bot: 98000"))

	// Clearing the override restores inheritance, not a saved copy of today's global cap.
	update("Renamed Dex", map[string]any{"contextWindow": nil})
	check("after clearing override", 98000)
	d.setContextWindow(t, 60000)
	check("inherit again after change", 60000)

	// A cap never enlarges a smaller model; clearing global returns to the native window.
	update("Renamed Dex", map[string]any{"modelId": "window-small"})
	check("smaller model", 36000)
	d.setContextWindow(t, nil)
	update("Renamed Dex", nil)
	check("native after global clear", 128000)
}

func TestUserContextWindowCapTriggersAutomaticCompaction(t *testing.T) {
	t.Parallel()
	// Given a normal-window model and a session that can accumulate compactable history.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "section")
	sessionID := d.newSession(t).ID
	w := d.watch(t, sessionID)
	turn := func() {
		t.Helper()
		previous := lastItem(&w.tr).ID
		d.send(t, sessionID, strings.Repeat("history ", 3750))
		w.until(t, "answer", func(tr *transcript) bool {
			last := lastItem(tr)
			return !tr.running && last.Kind == "assistant" && last.ID != previous
		})
	}
	for range 4 {
		turn()
	}
	if compaction("")(&w.tr) {
		t.Fatal("the native window already triggered compaction before the cap")
	}

	// When the user lowers the global cap, the next turn places a local summary and still answers.
	d.setContextWindow(t, 36000)
	turn()
	if !compaction("")(&w.tr) {
		t.Fatal("lowering the context window did not trigger automatic compaction")
	}
}

func TestUserCannotSaveInvalidContextWindows(t *testing.T) {
	t.Parallel()
	// Given a valid configured global cap and a bot override.
	d := startDex(t, t.TempDir(), "")
	d.setContextWindow(t, 48000)
	body := map[string]any{
		"name": "Dex", "provider": "faux", "modelId": "window", "thinkingLevel": "off", "contextWindow": 64000,
	}
	d.must(t, http.MethodPut, "/api/bots/default", body, nil)

	// When a user sends an invalid cap, the API rejects it rather than changing the settings.
	for _, invalid := range []any{0, -10, 1.5, 1 << 31, "64000"} {
		d.must(t, http.MethodPut, "/api/settings/context-window", map[string]any{"contextWindow": invalid}, nil, http.StatusBadRequest)
		body["contextWindow"] = invalid
		d.must(t, http.MethodPut, "/api/bots/default", body, nil, http.StatusBadRequest)
	}
	d.must(t, http.MethodPut, "/api/settings/context-window", map[string]any{}, nil, http.StatusBadRequest)

	// Then both settings still show their last valid value.
	var settings api.Settings
	d.must(t, http.MethodGet, "/api/settings", nil, &settings)
	if settings.ContextWindow == nil || *settings.ContextWindow != 48000 {
		t.Fatalf("global cap = %v, want 48000", settings.ContextWindow)
	}
	var bot api.Bot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	if bot.ContextWindow == nil || *bot.ContextWindow != 64000 {
		t.Fatalf("bot cap = %v, want 64000", bot.ContextWindow)
	}
}
