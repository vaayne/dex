//go:build !js

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/cliproc"
)

func TestUserRunsCLIBridgeWithoutOpeningDexUI(t *testing.T) {
	t.Parallel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, endpoint, token string
		wantFailure           bool
	}{
		{name: "missing-grant", wantFailure: true},
		{name: "stdin-closed", endpoint: "http://127.0.0.1:1/api/cli/mcp", token: cliproc.CLIMCPTokenPrefix + "fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, cliproc.CLIMCPBridge)
			cmd.Env = append(cmd.Environ(), "DEX_MCP_URL="+tc.endpoint, "DEX_MCP_TOKEN="+tc.token)
			out, err := cmd.Output()
			if len(out) != 0 {
				t.Fatalf("bridge wrote unexpected stdout: %q", out)
			}
			if tc.wantFailure {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(exit.Stderr), "requires a URL and a turn token") {
					t.Fatalf("bridge startup: %v, want a grant error on stderr and exit code 1", err)
				}
			} else if err != nil {
				t.Fatalf("stdin EOF must end the bridge: %v", err)
			}
		})
	}
}
