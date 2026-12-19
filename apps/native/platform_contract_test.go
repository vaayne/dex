package main

import "testing"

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
