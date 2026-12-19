package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func TestUserKeepsAnOldArtifactLinkAfterTheBotIsDeleted(t *testing.T) {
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

	// Then the old URL returns the original bytes, without a redirect, also after the Bot is deleted.
	legacy := legacyArtifactPath(s.b.ID, name)
	deleteCoder(t, d)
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
	// And a PDF is inline by its detected type, so the viewer can render it in place while
	// Download stays available; other unknown types stay attachments.
	telegramSource(t, s.dir, "form.pdf", []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n"))
	var pdf deliveredArtifact
	taskToolJSON(t, d, sessionID, "artifact_publish", map[string]any{"path": "form.pdf"}, &pdf)
	headers, body = readArtifactURL(t, d, pdf.URL)
	if headers.Get("Content-Type") != "application/pdf" || headers.Get("Content-Disposition") != `inline; filename=form.pdf` || !strings.HasPrefix(string(body), "%PDF-") {
		t.Fatalf("pdf headers: %v; body: %q", headers, body)
	}
	telegramSource(t, s.dir, "bundle.zip", []byte("PK\x03\x04zip-bytes"))
	var zip deliveredArtifact
	taskToolJSON(t, d, sessionID, "artifact_publish", map[string]any{"path": "bundle.zip"}, &zip)
	headers, _ = readArtifactURL(t, d, zip.URL)
	if headers.Get("Content-Disposition") != `attachment; filename=bundle.zip` {
		t.Fatalf("zip headers: %v", headers)
	}
	// And the Artifacts of the deleted Bot stay in the list.
	if rows := listArtifacts(t, d, s.b.ID); len(rows) != 1 {
		t.Fatalf("deleted Bot Artifacts: %+v", rows)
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

func TestUserSeesDescendantSessionArtifactsWithoutUnrelatedSessions(t *testing.T) {
	t.Parallel()
	// Given a parent session, a child session spawned from it, and an unrelated isolated session.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	parent := d.newSession(t)

	// Publish an artifact in the parent session first so the next newSession creates a separate session.
	telegramSource(t, dir, "parent.txt", []byte("from parent"))
	var parentArt deliveredArtifact
	taskToolJSON(t, d, parent.ID, "artifact_publish", map[string]any{"path": "parent.txt"}, &parentArt)

	unrelated := d.newSession(t)
	if unrelated.ID == parent.ID {
		t.Fatalf("unrelated session reused parent ID %d", parent.ID)
	}
	telegramSource(t, dir, "unrelated.txt", []byte("from unrelated"))
	var unrelatedArt deliveredArtifact
	taskToolJSON(t, d, unrelated.ID, "artifact_publish", map[string]any{"path": "unrelated.txt"}, &unrelatedArt)

	// Spawn a child session from parent whose turn publishes child.html.
	telegramSource(t, dir, "child.html", []byte("<p>from child</p>"))
	d.send(t, parent.ID, `session_new {"title":"Mockup worker","message":"artifact_publish {\"path\":\"child.html\"}"}`)

	// Wait until the descendant artifact query sees both parent and child artifacts.
	var tree api.ListArtifacts200JSONResponse
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		tree = api.ListArtifacts200JSONResponse{}
		d.must(t, http.MethodGet, fmt.Sprintf("/api/artifacts?botId=default&sessionId=%d&includeDescendants=true", parent.ID), nil, &tree)
		if len(tree.Artifacts) == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(tree.Artifacts) != 2 {
		t.Fatalf("descendant artifacts = %+v, want 2", tree.Artifacts)
	}

	// Then both parent and child artifacts appear (newest first), child carries its sessionTitle, and unrelated is excluded.
	if tree.Artifacts[0].Name != "child.html" || tree.Artifacts[1].Id != parentArt.ID {
		t.Fatalf("descendant artifacts = %+v, want [child.html, %s]", tree.Artifacts, parentArt.ID)
	}
	if tree.Artifacts[0].SessionTitle == nil || *tree.Artifacts[0].SessionTitle != "Mockup worker" {
		t.Fatalf("child sessionTitle = %v, want Mockup worker", tree.Artifacts[0].SessionTitle)
	}
	for _, a := range tree.Artifacts {
		if a.Id == unrelatedArt.ID {
			t.Fatalf("unrelated artifact %s leaked into descendant list", unrelatedArt.ID)
		}
	}

	// Without includeDescendants, only the parent's own artifact is returned.
	var direct api.ListArtifacts200JSONResponse
	d.must(t, http.MethodGet, fmt.Sprintf("/api/artifacts?botId=default&sessionId=%d", parent.ID), nil, &direct)
	if len(direct.Artifacts) != 1 || direct.Artifacts[0].Id != parentArt.ID {
		t.Fatalf("direct artifacts = %+v, want only parent", direct.Artifacts)
	}
}

func TestUserListsAllAutomationsAcrossBots(t *testing.T) {
	t.Parallel()
	// Given two bots each with an automation.
	s := startBots(t)
	body := map[string]any{
		"name":     "Morning check",
		"prompt":   "check status",
		"schedule": map[string]any{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC",
		"session":  "new",
		"enabled":  false,
	}
	s.d.must(t, http.MethodPost, "/api/bots/default/automations", body, nil, http.StatusCreated)
	body["name"] = "Coder check"
	s.d.must(t, http.MethodPost, "/api/bots/"+s.b.ID+"/automations", body, nil, http.StatusCreated)

	// When listing all automations across bots.
	var all api.ListAllAutomations200JSONResponse
	s.d.must(t, http.MethodGet, "/api/automations", nil, &all)
	if len(all.Automations) != 2 {
		t.Fatalf("all automations = %+v, want 2", all.Automations)
	}
	if all.Automations[0].BotID != "default" || all.Automations[1].BotID != s.b.ID {
		t.Fatalf("botIds = [%s, %s], want [default, %s]", all.Automations[0].BotID, all.Automations[1].BotID, s.b.ID)
	}

	// And filtering by botId returns only that bot's automations.
	var filtered api.ListAllAutomations200JSONResponse
	s.d.must(t, http.MethodGet, "/api/automations?botId="+s.b.ID, nil, &filtered)
	if len(filtered.Automations) != 1 || filtered.Automations[0].Name != "Coder check" || filtered.Automations[0].BotID != s.b.ID {
		t.Fatalf("filtered automations = %+v", filtered.Automations)
	}
}
