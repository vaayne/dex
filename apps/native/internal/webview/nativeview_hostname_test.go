package webview

import (
	"strings"
	"testing"
)

func TestAppleWorkspaceUsesUnifiedThinShellWithoutNativeNav(t *testing.T) {
	t.Parallel()
	// Given the two Apple hosts, when Web reads the workspace agent,
	// then both use DexShell/2 with no native navigation negotiation.
	for _, platform := range []string{"darwin", "ios"} {
		agent := appleWorkspaceAgent(platform)
		if !strings.Contains(agent, " DexShell/2") || strings.Contains(agent, " DexNativeNav/1") || strings.Contains(agent, " DexPhoneChats/1") {
			t.Errorf("unexpected %s workspace agent: %s", platform, agent)
		}
	}
}

func TestDeviceMachineTokenCarriesUsableHostname(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"MacBook-Pro.local":   "DexDeviceMachine/MacBook-Pro.local",
		"my mac":              "DexDeviceMachine/my-mac",
		"host_name-1.example": "DexDeviceMachine/host_name-1.example",
		"":                    "",
		"   ":                 "",
		"-.-":                 "",
	}
	for hostname, want := range cases {
		if got := deviceMachineToken(hostname); got != want {
			t.Errorf("deviceMachineToken(%q) = %q, want %q", hostname, got, want)
		}
	}
}
