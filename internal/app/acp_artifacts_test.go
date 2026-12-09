package app_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestUserEditsAnArtifactInTheProjectDirectoryOfAnAcpSession(t *testing.T) {
	t.Parallel()
	// Given a local ACP Session in a project directory, and an older report with the same path in the Bot Workspace.
	data := t.TempDir()
	d := startDex(t, data, "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	writeFile(t, filepath.Join(data, "agents", "default", "workspace", "report.md"), "workspace report")
	writeFile(t, filepath.Join(project, "report.md"), "project report")
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	turn := d.send(t, id, "first")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))

	// When the CLI publishes the path, the Artifact has the bytes of the project directory.
	var published deliveredArtifact
	text := requireAcpToolText(t, client, "artifact_publish", map[string]any{"path": "report.md"})
	if err := json.Unmarshal([]byte(text), &published); err != nil || published.ID == "" {
		t.Fatalf("artifact_publish: %s (%v)", text, err)
	}
	if _, body := readArtifactURL(t, d, published.URL); string(body) != "project report" {
		t.Fatalf("Version 1 = %q, want the project file", body)
	}

	// And it gets the Version, edits the returned path in the project directory, and publishes it with the ID.
	var got struct {
		Path string `json:"path"`
	}
	text = requireAcpToolText(t, client, "artifact_get", map[string]any{"id": published.ID})
	if err := json.Unmarshal([]byte(text), &got); err != nil || got.Path == "" || filepath.IsAbs(got.Path) {
		t.Fatalf("artifact_get: %s (%v)", text, err)
	}
	if body, err := os.ReadFile(filepath.Join(project, got.Path)); err != nil || string(body) != "project report" {
		t.Fatalf("copy in the project directory: %q (%v)", body, err)
	}
	writeFile(t, filepath.Join(project, got.Path), "edited report")
	var next deliveredArtifact
	text = requireAcpToolText(t, client, "artifact_publish", map[string]any{"path": got.Path, "artifactId": published.ID})

	// Then the Artifact has the next Version with the edited bytes.
	if err := json.Unmarshal([]byte(text), &next); err != nil || next.ID != published.ID || next.Version != 2 {
		t.Fatalf("artifact_publish of the copy: %s (%v)", text, err)
	}
	if _, body := readArtifactURL(t, d, next.URL); string(body) != "edited report" {
		t.Fatalf("Version 2 = %q", body)
	}
	finishAcpMCP(t, release, d, turn)
}
