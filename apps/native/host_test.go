package main

import (
	"testing"
)

func TestUserGetsPendingShareOnlyForReadyWorkspace(t *testing.T) {
	t.Parallel()
	var texts []string
	host := workspaceHost{target: "local", send: func(name string, detail any) {
		if name != "dex-native-share" {
			t.Fatalf("unexpected event %q", name)
		}
		texts = append(texts, detail.(sharedDraft).Text)
	}}
	host.queueShare(host.generation, sharedDraft{Text: "held for sign-in"})
	if len(texts) != 0 {
		t.Fatal("share was sent before the shell was ready")
	}
	host.setReady(true)
	if len(texts) != 1 || texts[0] != "held for sign-in" {
		t.Fatalf("delivered %v", texts)
	}
	host.setReady(false)
	host.queueShare(host.generation, sharedDraft{Text: "pending before switch"})
	old := host.generation
	host.switchTarget("https://other.example")
	host.switchTarget("local")
	host.queueShare(old, sharedDraft{Text: "finished reading after switch"})
	host.setReady(true)
	if len(texts) != 1 {
		t.Fatalf("delivered shares from before the switch: %v", texts)
	}
}
