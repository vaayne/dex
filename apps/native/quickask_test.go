package main

import (
	"encoding/json/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/vaayne/dex/apps/native/internal/webview"
)

func waitQuickAsk[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case value := <-events:
		return value
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Quick Ask request")
		var zero T
		return zero
	}
}

func TestOpenMainDestinationValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		msg       hostMessage
		wantOK    bool
		wantRoute string
		wantDraft string
	}{
		{"board", hostMessage{Kind: "board"}, true, "/board", ""},
		{"bot", hostMessage{Kind: "bot", BotID: "coder"}, true, "/b/coder", ""},
		{"badBot", hostMessage{Kind: "bot", BotID: "../etc"}, false, "", ""},
		{"session", hostMessage{Kind: "session", BotID: "coder", SessionID: 42, Draft: "Edit me"}, true, "/b/coder/s/42", "Edit me"},
		{"badSession", hostMessage{Kind: "session", BotID: "coder", SessionID: 0}, false, "", ""},
		{"task", hostMessage{Kind: "task", TaskKey: "T-355"}, true, "/board/T-355", ""},
		{"badTask", hostMessage{Kind: "task", TaskKey: "not-a-task"}, false, "", ""},
		{"artifact", hostMessage{Kind: "artifact", ArtifactID: "01900000-0000-7000-8000-000000000001", Version: 3}, true, "/artifacts?artifact=01900000-0000-7000-8000-000000000001&version=3", ""},
		{"badArtifact", hostMessage{Kind: "artifact", ArtifactID: "bad"}, false, "", ""},
		{"providers", hostMessage{Kind: "providers"}, true, "/settings/providers", ""},
		{"runners", hostMessage{Kind: "runners"}, true, "/settings/runners", ""},
		{"botSettings", hostMessage{Kind: "bot-settings", BotID: "coder"}, true, "/b/coder/bot", ""},
		{"botSettingsChannels", hostMessage{Kind: "bot-settings", BotID: "coder", Section: "channels"}, true, "/b/coder/bot#channels", ""},
		{"botSettingsBadSection", hostMessage{Kind: "bot-settings", BotID: "coder", Section: "other"}, false, "", ""},
		{"botSettingsBadBot", hostMessage{Kind: "bot-settings", BotID: "../etc"}, false, "", ""},
		{"sessions", hostMessage{Kind: "sessions", BotID: "coder"}, true, "/board?bot=coder", ""},
		{"sessionsBadBot", hostMessage{Kind: "sessions", BotID: "../etc"}, false, "", ""},
		{"unknown", hostMessage{Kind: "unknown"}, false, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route, draft, ok := openMainDestination(tc.msg)
			if ok != tc.wantOK || route != tc.wantRoute {
				t.Fatalf("got (%q, %v), want (%q, %v)", route, ok, tc.wantRoute, tc.wantOK)
			}
			gotDraft := ""
			if draft != nil {
				gotDraft = draft.Draft
			}
			if gotDraft != tc.wantDraft {
				t.Fatalf("draft = %q, want %q", gotDraft, tc.wantDraft)
			}
		})
	}
}

func TestQuickAskWebViewHandshakeLifecycleAndHandoff(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("Headless macOS panel test.")
	}
	var mount atomic.Uint64
	var authExpired atomic.Int32
	var handoffRoute string
	var handoffDraft string
	var handoffMount uint64
	var savedArtifacts []hostMessage
	var savedMounts []uint64
	var previewedArtifacts []struct {
		mountID    uint64
		artifactID string
		version    int
	}
	var curState *core.Signal[quickAskWorkspace]
	var panel *desktop.Window

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		mount.Store(1)
		curState = core.NewSignalFunc(cx, quickAskWorkspace{
			mountID: 1,
			client:  &workspaceClient{origin: "https://one.example.test"},
			onAuthExpired: func() {
				authExpired.Add(1)
			},
		}, nil)
		appearance := core.NewSignal(cx, core.AppearanceSystem)
		panel = openQuickAsk(cx, curState.Get, appearance, quickAskHandlers{
			showWindow: func() {},
			openMainTarget: func(m uint64, route string, draft *sessionDraftEvent) {
				handoffMount = m
				handoffRoute = route
				if draft != nil {
					handoffDraft = draft.Draft
				}
			},
			saveArtifact: func(m uint64, msg hostMessage) {
				savedMounts = append(savedMounts, m)
				savedArtifacts = append(savedArtifacts, msg)
			},
			previewArtifact: func(m uint64, artifactID string, version int) {
				previewedArtifacts = append(previewedArtifacts, struct {
					mountID    uint64
					artifactID string
					version    int
				}{mountID: m, artifactID: artifactID, version: version})
			},
		})
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}))

	app.Post(panel.Toggle)
	view := app.Surface("index:1")
	view.WaitFor("id:dex-workspace", 10*time.Second)

	// Verify Quick Ask disables TailRemote Viewer and targets /quick-ask.
	cfgRaw, _ := view.FindMounted("id:dex-workspace").NativeProps["config"].(string)
	var cfg webview.Config
	if err := json.Unmarshal([]byte(cfgRaw), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.InitialPath != "/quick-ask" || !cfg.DisableViewer {
		t.Fatalf("unexpected Quick Ask config: %+v", cfg)
	}

	const validArtifactID = "01900000-0000-7000-8000-000000000001"
	// Artifact actions arriving before quick-ask ready must be ignored.
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"saveArtifact","artifactId":"`+validArtifactID+`","version":1}`)
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"previewArtifact","artifactId":"`+validArtifactID+`","version":1}`)

	// Plain workspace ready (older server) must trigger quick-ask-incompatible.
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"ready","embedded":false}`)
	view.WaitFor("id:quick-ask-incompatible-shell", 5*time.Second)

	// Valid quick-ask ready clears incompatible and sends visibility.
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"ready","embedded":false,"surface":"quick-ask"}`)
	view.WaitForGone("id:quick-ask-incompatible-shell", 5*time.Second)

	if len(savedArtifacts) != 0 || len(previewedArtifacts) != 0 {
		t.Fatalf("artifact actions fired before ready: save=%d preview=%d", len(savedArtifacts), len(previewedArtifacts))
	}

	// Valid fixed-version and legacy saveArtifact plus valid previewArtifact delegate with mountID.
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"saveArtifact","artifactId":"`+validArtifactID+`","version":2}`)
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"saveArtifact","botId":"coder","name":"report.pdf"}`)
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"previewArtifact","artifactId":"`+validArtifactID+`","version":3}`)
	// Invalid payloads must be rejected.
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"saveArtifact","artifactId":"bad","version":0}`)
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"saveArtifact","botId":"coder","name":"../escape"}`)
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"previewArtifact","artifactId":"bad","version":1}`)

	view.WaitUntil(5*time.Second, func() bool { return len(savedArtifacts) == 2 && len(previewedArtifacts) == 1 })
	if savedMounts[0] != 1 || savedArtifacts[0].ArtifactID != validArtifactID || savedArtifacts[0].Version != 2 {
		t.Fatalf("unexpected version saveArtifact: mount=%d msg=%+v", savedMounts[0], savedArtifacts[0])
	}
	if savedMounts[1] != 1 || savedArtifacts[1].BotID != "coder" || savedArtifacts[1].Name != "report.pdf" {
		t.Fatalf("unexpected legacy saveArtifact: mount=%d msg=%+v", savedMounts[1], savedArtifacts[1])
	}
	if previewedArtifacts[0].mountID != 1 || previewedArtifacts[0].artifactID != validArtifactID || previewedArtifacts[0].version != 3 {
		t.Fatalf("unexpected previewArtifact: %+v", previewedArtifacts[0])
	}

	// Structured openMain handoff delivers route + one-shot draft.
	view.Emit("id:dex-workspace", "hostMessage", `{"op":"openMain","kind":"session","botId":"default","sessionId":7,"draft":"Fork text"}`)
	view.WaitUntil(5*time.Second, func() bool { return handoffRoute == "/b/default/s/7" })
	if handoffMount != 1 || handoffDraft != "Fork text" {
		t.Fatalf("handoff = (mount=%d route=%q draft=%q)", handoffMount, handoffRoute, handoffDraft)
	}
	if len(savedArtifacts) != 2 || len(previewedArtifacts) != 1 {
		t.Fatalf("invalid artifact payloads were accepted: save=%d preview=%d", len(savedArtifacts), len(previewedArtifacts))
	}

	// Hiding keeps the WebView mounted (preserves drafts) and sends visible=false.
	view.WaitFor("id:dex-workspace", 2*time.Second)
	foundHidden := false
	for _, cmd := range view.FindMounted("id:dex-workspace").NativeCommands {
		if raw, ok := cmd.Args.(string); ok && strings.Contains(raw, "dex-native-quick-ask-visible") && strings.Contains(raw, "false") {
			foundHidden = true
		}
	}
	if !foundHidden {
		t.Fatal("expected dex-native-quick-ask-visible=false when panel hid")
	}

	// Switching online A -> B updates activeMount and switches config to B.
	app.Post(func() {
		mount.Store(2)
		curState.Set(quickAskWorkspace{
			mountID: 2,
			client:  &workspaceClient{origin: "https://two.example.test"},
		})
	})
	view.WaitUntil(5*time.Second, func() bool {
		raw, _ := view.FindMounted("id:dex-workspace").NativeProps["config"].(string)
		return strings.Contains(raw, "https://two.example.test")
	})

	// Switching to offline/unauthenticated renders ShellView notice.
	app.Post(func() {
		curState.Set(quickAskWorkspace{needsAuth: true})
	})
	view.WaitFor("id:quick-ask-notice", 5*time.Second)
	if authExpired.Load() != 0 {
		t.Fatalf("unexpected authExpired calls: %d", authExpired.Load())
	}
}
