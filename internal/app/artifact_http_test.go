package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func TestUserKeepsAnOldArtifactLinkAfterTheBotIsArchived(t *testing.T) {
	t.Parallel()
	// Given a flat artifact of the Coder bot from before the upgrade.
	s := startBots(t)
	const name = "report #1.html"
	const original = "<!doctype html><script>console.log('report')</script>"
	s.d.stop()
	writeFile(t, filepath.Join(s.dir, "agents", s.b.ID, "artifacts", name), original)
	d := startDex(t, s.dir, "")
	s = &bots{t: t, d: d, dir: s.dir, conn: taskResultDB(t, s.dir), b: s.b}
	first := artifactNamed(t, d, s.b.ID, name)
	idPath := artifactPath(first.ID)
	if first.BotID != s.b.ID {
		t.Fatalf("upgraded Artifact: %+v", first)
	}

	// When another Bot adds a Version in its Session and the Owner renames the Artifact.
	sessionID := d.newSession(t).ID
	telegramSource(t, s.dir, "meta.json", []byte("new body"))
	taskToolJSON(t, d, sessionID, "artifact_publish", map[string]any{"path": "meta.json", "artifactId": first.ID}, new(deliveredArtifact))
	d.must(t, http.MethodPatch, idPath, map[string]string{"name": "Report"}, nil)
	var result api.ListArtifactVersions200JSONResponse
	d.must(t, http.MethodGet, idPath+"/versions", nil, &result)
	if result.Artifact.Name != "Report" || result.Artifact.Version != 2 || len(result.Versions) != 2 || result.Versions[1].FileName != "meta.json" ||
		result.Versions[0].BotId != s.b.ID || result.Versions[1].BotId != "default" || result.Versions[1].SessionId != sessionID {
		t.Fatalf("version history: %+v", result)
	}
	var filtered api.ListArtifacts200JSONResponse
	d.must(t, http.MethodGet, fmt.Sprintf("/api/artifacts?botId=default&sessionId=%d", sessionID), nil, &filtered)
	if len(filtered.Artifacts) != 1 || filtered.Artifacts[0].Id != first.ID {
		t.Fatalf("session list: %+v", filtered)
	}
	d.must(t, http.MethodGet, idPath+"/versions/0", nil, nil, http.StatusNotFound)

	// Then the old URL returns the original bytes, without a redirect, also after the Bot is archived.
	legacy := legacyArtifactPath(s.b.ID, name)
	archiveCoder(t, d)
	d.must(t, http.MethodGet, "/api/bots/"+s.b.ID+"/sessions", nil, nil, http.StatusNotFound)
	headers, body := readArtifactURL(t, d, legacy)
	if string(body) != original || headers.Get("Content-Type") != "text/html; charset=utf-8" || headers.Get("Content-Disposition") != `inline; filename="report #1.html"` || headers.Get("X-Content-Type-Options") != "nosniff" || headers.Get("Content-Security-Policy") != "sandbox allow-scripts; connect-src 'none'; form-action 'none'" {
		t.Fatalf("legacy body: %q; headers: %v", body, headers)
	}
	// And an SVG file is also inline, with the same sandbox headers.
	telegramSource(t, s.dir, "pic.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	var svg deliveredArtifact
	taskToolJSON(t, d, sessionID, "artifact_publish", map[string]any{"path": "pic.svg"}, &svg)
	headers, _ = readArtifactURL(t, d, svg.URL)
	if headers.Get("Content-Type") != "image/svg+xml" || headers.Get("Content-Disposition") != `inline; filename=pic.svg` || headers.Get("Content-Security-Policy") != "sandbox allow-scripts; connect-src 'none'; form-action 'none'" || headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("svg headers: %v", headers)
	}
	// And the Artifacts of the archived Bot stay in the list.
	if rows := listArtifacts(t, d, s.b.ID); len(rows) != 1 {
		t.Fatalf("archived Bot Artifacts: %+v", rows)
	}
}

func TestUserSeesNoArtifactsInANewStore(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	var empty api.ListArtifacts200JSONResponse
	d.must(t, http.MethodGet, "/api/artifacts", nil, &empty)
	if empty.Artifacts == nil || len(empty.Artifacts) != 0 {
		t.Fatalf("new store list = %#v", empty)
	}
}

func TestUserDoesNotStartWhenTheArtifactUpgradeFailsAndKeepsOldFiles(t *testing.T) {
	t.Parallel()
	// Given an old artifacts path that cannot be read as a directory, and an old file of another Bot.
	data := t.TempDir()
	writeFile(t, filepath.Join(data, "agents", "a-broken", "artifacts"), "not a directory")
	writeFile(t, filepath.Join(data, "agents", "b-valid", "artifacts", "keep.md"), "keep")

	// When Dex starts, the upgrade error stops it.
	a, err := app.Start(t.Context(), app.Config{DataDir: data, Home: t.TempDir(), FakeModel: true})
	if err == nil {
		_ = a.Close()
		t.Fatal("Dex started although the Artifact upgrade failed")
	}

	// Then the old file stays in place for the next start.
	if body, err := os.ReadFile(filepath.Join(data, "agents", "b-valid", "artifacts", "keep.md")); err != nil || string(body) != "keep" {
		t.Fatalf("old file = %q, %v", body, err)
	}
}
