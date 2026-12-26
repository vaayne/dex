package main

import "testing"

func TestSurfaceBridgeCodec(t *testing.T) {
	t.Parallel()
	if got, ok := encodeSurfaceNavigate("/board/T-1"); !ok || got != `{"name":"dex-native-navigate","detail":"/board/T-1"}` {
		t.Fatalf("encodeSurfaceNavigate = %q, %v", got, ok)
	}
	if _, ok := encodeSurfaceNavigate(""); ok {
		t.Fatal("encodeSurfaceNavigate accepted empty path")
	}
	if got, ok := encodeSurfaceAppearance("dark"); !ok || got != `{"name":"dex-native-appearance","detail":"dark"}` {
		t.Fatalf("encodeSurfaceAppearance = %q, %v", got, ok)
	}
	if got, ok := encodeSurfaceAppearance("unknown"); !ok || got != `{"name":"dex-native-appearance","detail":"system"}` {
		t.Fatalf("encodeSurfaceAppearance fallback = %q, %v", got, ok)
	}
	if got, ok := encodeSurfaceChatWidth("wide"); !ok || got != `{"name":"dex-native-chat-width","detail":"wide"}` {
		t.Fatalf("encodeSurfaceChatWidth = %q, %v", got, ok)
	}
	if got, ok := encodeSurfaceChatWidth("other"); !ok || got != `{"name":"dex-native-chat-width","detail":"centered"}` {
		t.Fatalf("encodeSurfaceChatWidth fallback = %q, %v", got, ok)
	}
	if got, ok := encodeSurfaceCommand("toggle-desktop"); !ok || got != `{"name":"dex-native-command","detail":"toggle-desktop"}` {
		t.Fatalf("encodeSurfaceCommand = %q, %v", got, ok)
	}
	if _, ok := encodeSurfaceCommand(""); ok {
		t.Fatal("encodeSurfaceCommand accepted empty command")
	}

	var ready bool
	var navigated, external, shortcut, appearance, chatWidth string
	var authExpired bool
	var gotMeta botMeta
	props := webSurfaceProps{
		OnNavigate:     func(p string) { navigated = p },
		OnExternal:     func(u string) { external = u },
		OnShortcut:     func(a string) { shortcut = a },
		OnAppearance:   func(v string) { appearance = v },
		OnChatWidth:    func(v string) { chatWidth = v },
		OnAuthRequired: func() { authExpired = true },
		OnBotMeta:      func(m botMeta) { gotMeta = m },
	}
	dispatchSurfaceEvent(`{"op":"ready","embedded":true}`, props, func() { ready = true })
	dispatchSurfaceEvent(`{"op":"navigate","path":"/board"}`, props, nil)
	dispatchSurfaceEvent(`{"op":"openExternal","url":"https://example.com"}`, props, nil)
	dispatchSurfaceEvent(`{"op":"shortcut","action":"search"}`, props, nil)
	dispatchSurfaceEvent(`{"op":"appearance","value":"light"}`, props, nil)
	dispatchSurfaceEvent(`{"op":"chatWidth","value":"wide"}`, props, nil)
	dispatchSurfaceEvent(`{"op":"authRequired"}`, props, nil)
	dispatchSurfaceEvent(`{"op":"botMeta","botId":"alpha","isChat":true,"sessionId":42,"taskKey":"T-12","desktopAvailable":true,"desktopOpen":true,"desktopRunnerName":"Local","automationFailed":true,"instructionsDirty":true}`, props, nil)

	if !ready || navigated != "/board" || external != "https://example.com" || shortcut != "search" || appearance != "light" || chatWidth != "wide" || !authExpired {
		t.Fatalf("unexpected dispatch results: ready=%v nav=%q ext=%q sc=%q app=%q width=%q auth=%v",
			ready, navigated, external, shortcut, appearance, chatWidth, authExpired)
	}
	if gotMeta.BotID != "alpha" || !gotMeta.IsChat || gotMeta.SessionID != 42 || gotMeta.TaskKey != "T-12" || !gotMeta.DesktopAvailable || !gotMeta.DesktopOpen || gotMeta.DesktopRunnerName != "Local" || !gotMeta.AutomationFailed || !gotMeta.InstructionsDirty {
		t.Fatalf("unexpected botMeta: %+v", gotMeta)
	}
}
