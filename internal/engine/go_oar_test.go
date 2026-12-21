package engine

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEngineRunsCodexThroughGoOARNotConfiguredProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	called := filepath.Join(dir, "configured-program-called")
	custom := filepath.Join(dir, "custom-cli")
	if err := os.WriteFile(custom, []byte("#!/bin/sh\necho called >> "+called+"\nexit 9\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin, _ := writeFakeCodex(t, nil)
	env := []string{"PATH=" + bin, "HOME=" + t.TempDir()}
	binding := CLIBinding{Command: custom, Runtime: "codex", Cwd: dir, local: localCLILauncher{program: custom, env: env}}
	proc, err := binding.start(t.Context(), []string{"run", "--json", "--", "codex", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.stdout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "new: hello") || !strings.Contains(string(out), `"kind":"frame"`) {
		t.Fatalf("Go OAR Codex output = %q", out)
	}
	result := proc.stop(true)
	if result.ExitCode != 0 {
		t.Fatalf("stop = %+v", result)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatal("configured program was executed with OAR CLI arguments")
	}
}
