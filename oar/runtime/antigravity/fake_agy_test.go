package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/testutil/fakeagy"
)

func TestMain(m *testing.M) {
	if os.Getenv("DEX_FAKE_AGY") == "1" {
		var args []string
		for i, arg := range os.Args {
			if arg == "--" {
				args = os.Args[i+1:]
				break
			}
		}
		os.Exit(fakeagy.Run(args))
	}
	os.Exit(m.Run())
}

func writeFakeAgy(t *testing.T, behavior *fakeagy.Behavior) string {
	t.Helper()
	bin := t.TempDir()
	state := t.TempDir()
	if _, err := fakeagy.WriteWrapper(bin, state); err != nil {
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
	return bin
}

func fakeAgyEnv(bin, home string) []string {
	return []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + os.TempDir()}
}
