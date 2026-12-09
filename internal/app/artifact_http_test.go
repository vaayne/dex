package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

func TestUserKeepsAnOldArtifactLinkAndAttachesItsOriginalVersion(t *testing.T) {
	t.Parallel()
	// Given a flat artifact from before the upgrade.
	data := t.TempDir()
	const name = "report #1.html"
	const original = "<!doctype html><script>console.log('report')</script>"
	writeFile(t, filepath.Join(data, "agents", "default", "artifacts", name), original)
	d := startDex(t, data, "")
	first := artifactNamed(t, d, "default", name)
	idPath := artifactPath("default", first.ID)

	// When a Session adds a Version and the Owner renames the Artifact.
	sessionID := d.newSession(t).ID
	telegramSource(t, data, "meta.json", []byte("new body"))
	taskToolJSON(t, d, sessionID, "artifact_publish", map[string]any{"path": "meta.json", "artifactId": first.ID}, new(deliveredArtifact))
	d.must(t, http.MethodPatch, idPath, map[string]string{"name": "Report"}, nil)
	var result api.ListArtifactVersions200JSONResponse
	d.must(t, http.MethodGet, idPath+"/versions", nil, &result)
	if result.Artifact.Name != "Report" || result.Artifact.Version != 2 || len(result.Versions) != 2 || result.Versions[1].FileName != "meta.json" {
		t.Fatalf("version history: %+v", result)
	}
	var filtered api.ListArtifacts200JSONResponse
	d.must(t, http.MethodGet, fmt.Sprintf("%s?sessionId=%d", artifactPath("default", ""), sessionID), nil, &filtered)
	if len(filtered.Artifacts) != 1 || filtered.Artifacts[0].Id != first.ID {
		t.Fatalf("session list: %+v", filtered)
	}

	// Then the old URL returns the original bytes, without a redirect or an HTML preview.
	headers, body := readArtifactURL(t, d, artifactPath("default", name))
	if string(body) != original || headers.Get("Content-Type") != "application/octet-stream" || headers.Get("X-Content-Type-Options") != "nosniff" || headers.Get("Content-Security-Policy") != "sandbox allow-scripts; connect-src 'none'; form-action 'none'" {
		t.Fatalf("legacy body: %q; headers: %v", body, headers)
	}
	// An attach request uses the same fixed Version and does not overwrite the workspace source.
	var upload api.Attachment
	d.must(t, http.MethodPost, first.URL+"/attach", nil, &upload, http.StatusCreated)
	if body, err := os.ReadFile(filepath.Join(data, "agents", "default", "workspace", upload.Path)); err != nil || string(body) != original || upload.Name != name {
		t.Fatalf("upload: %+v; body=%q; error=%v", upload, body, err)
	}
	d.must(t, http.MethodGet, idPath+"/versions/0", nil, nil, http.StatusNotFound)
}
