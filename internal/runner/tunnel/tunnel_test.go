package tunnel

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestUserRejectsUnsafeTailcatInputs(t *testing.T) {
	if !Enabled {
		t.Skip("requires mise run tailcat test")
	}
	switch os.Getenv("DEX_TEST_TAILCAT_INPUT") {
	case "debug":
		// Tailcat cached the setting before this process could clear it.
		if err := os.Unsetenv("TS_DEBUG_ADDR"); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "address")
		closeTunnel, err := Listen(t.Context(), path, http.NotFoundHandler(), make(chan error, 1))
		if err == nil {
			closeTunnel()
			t.Fatal("started with address logging")
		}
		if !strings.Contains(err.Error(), "TS_DEBUG_ADDR") {
			t.Fatal("missing debug warning")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("unexpected address file")
		}
	case "fifo":
		state := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(state, "tailcat"), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, err := Client(t.Context(), state)
		if err == nil || !strings.Contains(err.Error(), "private address file") {
			t.Fatal("expected file type rejection")
		}
	default:
		t.Parallel()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range []string{"debug", "fifo"} {
			t.Run(input, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestUserRejectsUnsafeTailcatInputs$") //nolint:gosec // Run the current test executable.
				cmd.Env = append(os.Environ(), "DEX_TEST_TAILCAT_INPUT="+input, "TS_DEBUG_ADDR=0")
				if input == "debug" {
					cmd.Env = append(cmd.Env, "TS_DEBUG_ADDR=1")
				}
				out, err := cmd.CombinedOutput()
				if ctx.Err() != nil {
					t.Fatal("blocked on unsafe input")
				}
				if err != nil || !bytes.Equal(bytes.TrimSpace(out), []byte("PASS")) {
					t.Fatal("expected rejection without diagnostic output")
				}
			})
		}
	}
}
