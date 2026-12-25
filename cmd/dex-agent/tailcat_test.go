package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/runner/tunnel"
)

func TestUserCannotEnrollWithInvalidTailcatAddress(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	const invalid = "invalid-private-value"
	if err := os.WriteFile(filepath.Join(state, "tailcat"), []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	err := command(t.Context(), []string{"enroll", "-state", state, "-url", "tailcat", "-id", "test"}, strings.NewReader("test-code"))
	want := "HTTPS origin"
	if tunnel.Enabled {
		want = "invalid Tailcat address"
	}
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), invalid) {
		t.Fatal("expected a redacted address error")
	}
}
