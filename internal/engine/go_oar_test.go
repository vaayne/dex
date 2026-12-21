package engine

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEngineNeverHandsOARArgsToNativeProvider(t *testing.T) {
	dir := t.TempDir()
	// A real codex on PATH must not receive OAR CLI arguments such as "run --json".
	called := filepath.Join(dir, "native-called")
	codex := filepath.Join(dir, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\necho \"$@\" >> "+called+"\nexit 9\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// The configured OAR command is a fixture shell script, like the engine tests.
	oar := filepath.Join(dir, "custom-cli")
	if err := os.WriteFile(oar, []byte("#!/bin/sh\nprintf '%s\\n' '{\"kind\":\"frame\",\"sessionId\":\"s1\",\"body\":{\"events\":[{\"kind\":\"text_delta\",\"text\":\"ok\"}]}}'\nprintf '%s\\n' '{\"outcome\":{\"kind\":\"completed\"}}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	binding := CLIBinding{Command: oar, Runtime: "codex", Cwd: dir, local: localCLILauncher{program: oar, env: os.Environ()}}
	proc, err := binding.start(t.Context(), []string{"run", "--json", "--", "codex", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(proc.stdout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "text_delta") {
		t.Fatalf("configured OAR command did not run: %q", out)
	}
	result := proc.stop(true)
	if result.ExitCode != 0 {
		t.Fatalf("stop = %+v", result)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatal("native codex was started with OAR CLI arguments")
	}
}
