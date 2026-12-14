package app_test

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

func decodeTool(t *testing.T, answer string, out any) {
	t.Helper()
	text, ok := strings.CutPrefix(answer, "tool: ")
	if !ok {
		t.Fatalf("tool answer: %s", answer)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		t.Fatalf("tool answer %q: %v", answer, err)
	}
}

func TestUserReceivesEachNoticeWithItsOwnVersion(t *testing.T) {
	t.Parallel()
	// Given a Bot that sends out/report.txt with notify_user, changes it, and sends it again.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	d.setModel(t, "tool")
	main := d.mainSession(t)
	var results [2]struct {
		Artifact deliveredArtifact `json:"artifact"`
	}
	for i, body := range []string{"first bytes", "second bytes"} {
		telegramSource(t, data, "report.txt", []byte(body))
		answer := taskTool(t, d, main, "notify_user", map[string]any{"content": "Report " + body, "publish": "report.txt", "channel": "telegram", "final": false})
		decodeTool(t, strings.Replace(answer, "Queued via Outbox: ", "", 1), &results[i])
	}
	first, second := results[0], results[1]

	// Then the result names the Version of each call, and each notice has the bytes of its own Version.
	if first.Artifact.ID == "" || first.Artifact.ID != second.Artifact.ID || first.Artifact.Version != 1 || second.Artifact.Version != 2 {
		t.Fatalf("results = %+v and %+v", first, second)
	}
	for i, want := range []string{"first bytes", "second bytes"} {
		if media := nextTelegramMedia(t, tg.mediaSent); media.Name != "report.txt" || media.Body != want {
			t.Fatalf("Telegram attachment %d = %+v", i, media)
		}
	}
	for url, want := range map[string]string{first.Artifact.URL: "first bytes", second.Artifact.URL: "second bytes"} {
		if _, body := readArtifactURL(t, d, url); string(body) != want {
			t.Fatalf("%s = %q, want %q", url, body, want)
		}
	}
	if got := listArtifacts(t, d, "default"); len(got) != 1 || got[0].Version != 2 {
		t.Fatalf("Artifacts = %+v", got)
	}
}

func TestUserContinuesAnArtifactInANewSession(t *testing.T) {
	t.Parallel()
	// Given a report that an earlier Session published.
	data := t.TempDir()
	d := startDex(t, data, "")
	telegramSource(t, data, "out.md", []byte("# Week 1\n"))
	first := deliverArtifact(t, d, d.newSession(t).ID, "out.md")

	// When a new Session finds it, copies it, edits the copy, and publishes with the ID.
	later := d.newSession(t).ID
	var found []deliveredArtifact
	decodeTool(t, taskTool(t, d, later, "artifact_list", map[string]any{"botId": "default"}), &found)
	if len(found) != 1 || found[0].ID != first.ID || found[0].BotID != "default" || found[0].SessionID == 0 {
		t.Fatalf("artifact_list = %+v", found)
	}
	var got struct {
		Path    string `json:"path"`
		Version int    `json:"version"`
	}
	decodeTool(t, taskTool(t, d, later, "artifact_get", map[string]any{"id": first.ID}), &got)
	copied := filepath.Join(data, "agents", "default", "workspace", got.Path)
	if body, err := os.ReadFile(copied); err != nil || string(body) != "# Week 1\n" || got.Version != 1 {
		t.Fatalf("copy %+v = %q, %v", got, body, err)
	}
	if err := os.WriteFile(copied, []byte("# Week 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var next deliveredArtifact
	decodeTool(t, taskTool(t, d, later, "artifact_publish", map[string]any{"path": got.Path, "artifactId": first.ID}), &next)

	// Then the Artifact has version 2 with the edited bytes, and the first Version is unchanged.
	if next.ID != first.ID || next.Version != 2 {
		t.Fatalf("next = %+v", next)
	}
	for url, want := range map[string]string{first.URL: "# Week 1\n", next.URL: "# Week 2\n"} {
		if _, body := readArtifactURL(t, d, url); string(body) != want {
			t.Fatalf("%s = %q, want %q", url, body, want)
		}
	}
}

func TestUserAnotherBotFindsGetsAndAddsAVersion(t *testing.T) {
	t.Parallel()
	// Given a child Session of the Coder bot that published a report.
	s := startBots(t)
	writeFile(t, filepath.Join(s.dir, "agents", s.b.ID, "workspace", "report.md"), "# Child report\n")
	parent := s.session("default")
	parent.newChild(map[string]any{"bot": "Coder", "title": "Files", "message": `artifact_publish {"path":"report.md"}`, "provider": "faux", "modelId": "tool"})
	waitResults(t, s.conn, parent.id, 1)
	first := listArtifacts(t, s.d, s.b.ID)[0]

	// When a Session of the default bot lists all Bots, it finds the report with its Bot and Session.
	finder := s.session("default")
	var found []deliveredArtifact
	decodeTool(t, strings.Replace(finder.call("artifact_list", map[string]any{}), "spawn: ", "tool: ", 1), &found)
	if len(found) != 1 || found[0].ID != first.ID || found[0].BotID != s.b.ID || found[0].SessionID != first.SessionID {
		t.Fatalf("artifact_list = %+v", found)
	}
	// And it copies the file into its own Workspace, edits it, and adds the next Version.
	var got struct {
		Path string `json:"path"`
	}
	decodeTool(t, strings.Replace(finder.call("artifact_get", map[string]any{"id": first.ID}), "spawn: ", "tool: ", 1), &got)
	copied := filepath.Join(s.dir, "agents", "default", "workspace", got.Path)
	if body, err := os.ReadFile(copied); err != nil || string(body) != "# Child report\n" {
		t.Fatalf("copy %q = %q, %v", got.Path, body, err)
	}
	writeFile(t, copied, "# Edited\n")
	var next deliveredArtifact
	decodeTool(t, strings.Replace(finder.call("artifact_publish", map[string]any{"path": got.Path, "artifactId": first.ID}), "spawn: ", "tool: ", 1), &next)

	// Then each Version shows the Bot that published it, and the first Version is unchanged.
	var history api.ListArtifactVersions200JSONResponse
	s.d.must(t, http.MethodGet, artifactPath(first.ID)+"/versions", nil, &history)
	if next.Version != 2 || len(history.Versions) != 2 || history.Versions[0].BotId != s.b.ID || history.Versions[1].BotId != "default" || history.Versions[1].SessionId != finder.id {
		t.Fatalf("next=%+v history=%+v", next, history)
	}
	if _, body := readArtifactURL(t, s.d, first.URL); string(body) != "# Child report\n" {
		t.Fatalf("version 1 = %q", body)
	}
}
