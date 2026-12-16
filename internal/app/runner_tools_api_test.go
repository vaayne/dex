package app_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserCallsRunnerToolsInAnApiSession(t *testing.T) {
	t.Parallel()
	// Given an API Session with a project, and a PNG file in the Bot workspace.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	project := t.TempDir()
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "dot.png"), img.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	id := d.newSession(t).ID
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/project", id), map[string]string{"cwd": project}, nil)
	d.setModel(t, "direct-content")

	// When the model reads the PNG with runner_read, then the result has an image block.
	got := taskTurn(t, d, id, `runner_read {"runnerId":"local","path":"dot.png"}`)
	if !strings.Contains(got, `"type":"image"`) || !strings.Contains(got, `"mimeType":"image/png"`) {
		t.Fatalf("runner_read of a PNG did not return an image block: %q", got)
	}

	// When the model runs runner_bash, then the command starts in the Bot workspace, not in the project.
	got = taskTurn(t, d, id, `runner_bash {"runnerId":"local","command":"pwd"}`)
	if !strings.Contains(got, workspace) || strings.Contains(got, project) {
		t.Fatalf("runner_bash did not start in the Bot workspace %q: %q", workspace, got)
	}

	// When the model omits runnerId, then runner_bash starts in the project, as the native bash does.
	got = taskTurn(t, d, id, `runner_bash {"command":"pwd"}`)
	if !strings.Contains(got, project) {
		t.Fatalf("runner_bash without runnerId did not start in the project %q: %q", project, got)
	}
}
