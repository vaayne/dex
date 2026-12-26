//go:build !js

package webview

import "testing"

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
