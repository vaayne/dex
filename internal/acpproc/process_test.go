package acpproc_test

import (
	"runtime"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/acpproc"
)

func TestGracefulStopExitsPromptlyOnStdinEOF(t *testing.T) {
	t.Parallel()

	proc, err := acpproc.Start(t.Context(), acpproc.Spec{
		Program: "/bin/sh",
		Args:    []string{"-c", "cat >/dev/null"},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	start := time.Now()
	exited := proc.Stop(true)
	elapsed := time.Since(start)

	if !exited {
		t.Fatalf("expected process group %d to exit", proc.Pgid)
	}
	if code := proc.ExitCode(); code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
	if runtime.GOOS == "linux" && elapsed >= time.Second {
		t.Fatalf("expected graceful stop to return promptly on stdin EOF, took %v", elapsed)
	}
}

func TestGracefulStopKillsUnresponsiveProcessAfterTimeout(t *testing.T) {
	t.Parallel()

	proc, err := acpproc.Start(t.Context(), acpproc.Spec{
		Program: "/bin/sh",
		Args:    []string{"-c", "exec sleep 30"},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	start := time.Now()
	exited := proc.Stop(true)
	elapsed := time.Since(start)

	if !exited {
		t.Fatalf("expected process group %d to be killed and cleaned up", proc.Pgid)
	}
	if code := proc.ExitCode(); code != -1 {
		t.Fatalf("expected signal exit code -1, got %d", code)
	}
	if runtime.GOOS == "linux" {
		if elapsed < 2500*time.Millisecond {
			t.Fatalf("expected graceful stop to wait ~3s before SIGKILL, took %v", elapsed)
		}
		if elapsed >= 6*time.Second {
			t.Fatalf("expected graceful stop to finish promptly after 3s timeout, took %v", elapsed)
		}
	}
}
