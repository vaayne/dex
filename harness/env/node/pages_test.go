package node_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/env/node"
)

func TestReadLinesAndDirectoryPages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fs := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: t.TempDir()})
	long := strings.Repeat("界", 30000)
	for _, name := range []string{"a", "b", "c"} {
		if err := fs.WriteFile(ctx, name, "\ufeff"+long+"\r\n\nend"); err != nil {
			t.Fatal(err)
		}
	}
	lines, err := env.ReadTextLines(ctx, fs, "a", &env.ReadTextLinesOptions{MaxLines: new(2)})
	if err != nil || len(lines) != 2 || lines[0] != long+"\r" || lines[1] != "" {
		t.Fatalf("bounded read: %d lines, %v", len(lines), err)
	}
	r, err := env.OpenTextLineReader(ctx, fs, "a")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.ReadLine(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	for _, want := range []env.TextLine{{Text: long + "\r", Terminated: true}, {Terminated: true}, {Text: "end"}} {
		line, err := r.ReadLine(ctx)
		if err != nil || line == nil || *line != want {
			t.Fatalf("line mismatch: %v", err)
		}
	}
	if line, err := r.ReadLine(ctx); line != nil || err != nil {
		t.Fatalf("EOF %v, %v", line, err)
	}
	dir, err := fs.OpenDirReader(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close(ctx)
	names := map[string]bool{}
	for {
		page, err := dir.Next(ctx, 2)
		if err != nil || len(page.Entries) > 2 {
			t.Fatalf("page %+v, %v", page, err)
		}
		for _, entry := range page.Entries {
			if names[entry.Name] {
				t.Fatalf("repeated %q", entry.Name)
			}
			names[entry.Name] = true
		}
		if page.Done {
			break
		}
	}
	if len(names) != 3 {
		t.Fatalf("entries %v", names)
	}
}
