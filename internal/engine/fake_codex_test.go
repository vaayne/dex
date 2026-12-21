package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/testutil/fakecodex"
)

func fakeCodexArgs() []string {
	for i, arg := range os.Args {
		if arg == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func TestMain(m *testing.M) {
	if os.Getenv("DEX_FAKE_CODEX") == "1" {
		os.Exit(fakecodex.Run(fakeCodexArgs()))
	}
	os.Exit(m.Run())
}

// writeFakeCodex installs a fake codex wrapper and writes behavior.json when
// behavior is non-nil. It returns the executable directory and the state dir.
func writeFakeCodex(t *testing.T, behavior *fakecodex.Behavior) (string, string) {
	t.Helper()
	bin := t.TempDir()
	state := t.TempDir()
	if _, err := fakecodex.WriteWrapper(bin, state); err != nil {
		t.Fatal(err)
	}
	if behavior != nil {
		data, err := json.Marshal(behavior)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "behavior.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return bin, state
}

func pathWith(dir string) string {
	if existing := os.Getenv("PATH"); existing != "" {
		return dir + string(os.PathListSeparator) + existing
	}
	return dir
}

func writeFakeCodexProjectBehavior(t *testing.T, cwd string, behavior fakecodex.Behavior) {
	t.Helper()
	data, err := json.Marshal(behavior)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "fake-codex-behavior.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

var _ = strings.TrimSpace

func rewriteFakeCodexBehavior(t *testing.T, state string, behavior fakecodex.Behavior) {
	t.Helper()
	data, err := json.Marshal(behavior)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "behavior.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}
