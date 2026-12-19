package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPlatformContractPOC(t *testing.T) {
	adapter := NewPOCShellAdapter(HostCapabilities{Platform: "web", CanOpenURL: true})
	state, err := adapter.Execute(ActionOpenBoard, NavigationContract{Route: "/bots"})
	if err != nil || state.Route != "/board" {
		t.Fatalf("open board = %#v, %v", state, err)
	}
	state.Overlay, state.CanGoBack = "task", true
	state, err = adapter.Execute(ActionCloseOverlay, state)
	if err != nil || state.Overlay != "" || state.Route != "/board" {
		t.Fatalf("close overlay = %#v, %v", state, err)
	}
	if _, err := adapter.Execute(ActionID("unknown"), state); err == nil {
		t.Fatal("unknown action was accepted")
	}
}

func TestBackClosesOverlayBeforeChangingRoute(t *testing.T) {
	adapter := NewPOCShellAdapter(HostCapabilities{})
	state := NavigationContract{Route: "/b/bot-demo/s/42", Overlay: "task-1", CanGoBack: true}
	var err error
	state, err = adapter.Execute(ActionBack, state)
	if err != nil || state.Route != "/b/bot-demo/s/42" || state.Overlay != "" {
		t.Fatalf("first back = %#v, %v", state, err)
	}
	state, err = adapter.Execute(ActionBack, state)
	if err != nil || state.Route != "/bots" || state.CanGoBack {
		t.Fatalf("second back = %#v, %v", state, err)
	}
}

func TestNativeReadsCanonicalFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "fixtures", "cross-platform-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Navigation NavigationContract `json:"navigation"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Navigation.Route != "/b/bot-demo/s/42" || fixture.Navigation.Overlay != "task-1" {
		t.Fatalf("fixture navigation = %#v", fixture.Navigation)
	}
}

func TestPlatformContractJSONShape(t *testing.T) {
	in := NavigationContract{Route: "/board/task-1", CanGoBack: true}
	var out NavigationContract
	if err := roundTripContract(in, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("round trip = %#v, want %#v", out, in)
	}
}

func TestMissingHostCapabilityFails(t *testing.T) {
	adapter := NewPOCShellAdapter(HostCapabilities{})
	if _, err := adapter.Execute(ActionOpenURL, NavigationContract{Route: "/board"}); err == nil {
		t.Fatal("missing URL capability was accepted")
	}
}

func TestCloseOverlayRequiresOverlay(t *testing.T) {
	adapter := NewPOCShellAdapter(HostCapabilities{})
	if _, err := adapter.Execute(ActionCloseOverlay, NavigationContract{Route: "/board"}); err == nil {
		t.Fatal("closed overlay accepted")
	}
}
