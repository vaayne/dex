package cliproc_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/cliproc"
)

func TestUserStopsGracefulCLI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, script string
		code         int
	}{
		{"trap", "trap 'exit 9' TERM; printf ready; read -r line", 9},
		{"ignore", "trap '' TERM; printf ready; exec /bin/sleep 60", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			p, err := cliproc.Start(ctx, cliproc.Spec{Program: "/bin/sh", Args: []string{"-c", "printf '%09000dend' 1 >&2; " + tc.script}, GracefulTerm: true, CaptureStderr: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(p.Stdout, make([]byte, 5)); err != nil {
				p.Stop(false)
				t.Fatal(err)
			}
			start := time.Now()
			cancel()
			if !p.Stop(false) || p.ExitCode() != tc.code || tc.code < 0 && time.Since(start) < 5*time.Second {
				t.Fatalf("exit %d after %v", p.ExitCode(), time.Since(start))
			}
			if got := p.Stderr(); len(got) != 8192 || !strings.HasSuffix(got, "1end") {
				t.Fatalf("unexpected stderr tail (%d bytes)", len(got))
			}
		})
	}
}
