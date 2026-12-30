package app_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserEditsAnArtifactInTheWorkdirOfACLISession(t *testing.T) {
	t.Parallel()
	// Given a local CLI Session in a working directory, and an older report with the same path in the Bot Workspace.
	data := t.TempDir()
	d := startDex(t, data, "")
	registerCLIProvider(t, d)
	workdir := t.TempDir()
	writeFile(t, filepath.Join(data, "agents", "default", "workspace", "report.md"), "workspace report")
	writeFile(t, filepath.Join(workdir, "report.md"), "workdir report")
	release := holdCLIMCP(t, workdir)
	id := newMachineCLISession(t, d, "", workdir)
	turn := d.send(t, id, "first")
	client := connectCLIMCP(t, awaitCLIMCP(t, workdir))

	if prompt := cliSystemPrompt(t, workdir); !strings.Contains(prompt, "artifact_publish uses the Session CLI cwd.") {
		t.Error("missing custom artifact root before first call")
	}
	search := callCLIMeta(t, client, "tool_search", map[string]any{"query": "artifact_publish", "limit": 1})
	hint := cliMCPText(t, search)
	for _, want := range []string{"source Session", "runner_read without runnerId", "current Runner", "CLI cwd", "Bot workspace", "20 MiB", "studio/mobile.html", "artifact_list"} {
		if !strings.Contains(hint, want) || strings.Contains(hint, workdir) {
			t.Fatalf("publish guidance missing %q or disclosed cwd: %s", want, hint)
		}
	}
	requireCLIToolError(t, client, "artifact_publish", map[string]any{"path": filepath.Join(workdir, "report.md")}, "CLI cwd")

	// When the CLI publishes the path, the Artifact has the bytes of the working directory.
	var published deliveredArtifact
	text := requireCLIToolText(t, client, "artifact_publish", map[string]any{"path": "report.md"})
	if err := json.Unmarshal([]byte(text), &published); err != nil || published.ID == "" {
		t.Fatalf("artifact_publish: %s (%v)", text, err)
	}
	if _, body := readArtifactURL(t, d, published.URL); string(body) != "workdir report" {
		t.Fatalf("Version 1 = %q, want the workdir file", body)
	}

	// And it gets the Version, edits the returned path in the working directory, and publishes it with the ID.
	var got struct {
		Path string `json:"path"`
	}
	text = requireCLIToolText(t, client, "artifact_get", map[string]any{"id": published.ID})
	if err := json.Unmarshal([]byte(text), &got); err != nil || got.Path == "" || filepath.IsAbs(got.Path) {
		t.Fatalf("artifact_get: %s (%v)", text, err)
	}
	if body, err := os.ReadFile(filepath.Join(workdir, got.Path)); err != nil || string(body) != "workdir report" {
		t.Fatalf("copy in the working directory: %q (%v)", body, err)
	}
	writeFile(t, filepath.Join(workdir, got.Path), "edited report")
	var next deliveredArtifact
	text = requireCLIToolText(t, client, "artifact_publish", map[string]any{"path": got.Path, "artifactId": published.ID})

	// Then the Artifact has the next Version with the edited bytes.
	if err := json.Unmarshal([]byte(text), &next); err != nil || next.ID != published.ID || next.Version != 2 {
		t.Fatalf("artifact_publish of the copy: %s (%v)", text, err)
	}
	if _, body := readArtifactURL(t, d, next.URL); string(body) != "edited report" {
		t.Fatalf("Version 2 = %q", body)
	}
	finishCLIMCP(t, release, d, turn)
}
