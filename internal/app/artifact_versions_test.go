package app_test

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestUserSendsTheCheckedVersionAfterTheWorkspaceFileChanges(t *testing.T) {
	t.Parallel()
	// Given a Bot that published a report and then changed the workspace file.
	data := t.TempDir()
	tg, wx := newFakeTelegram(t), newFakeWechat(t)
	d := startTelegramAndWechat(t, tg, wx, data, map[string]any{"token": fakeToken, "allowedUsers": []int64{42}})
	telegramSource(t, data, "report.txt", []byte("checked bytes"))
	main := d.mainSession(t)
	published := deliverArtifact(t, d, main, "report.txt")
	telegramSource(t, data, "report.txt", []byte("changed after the check"))

	// When it sends that Version with notify_user, the result names the exact Version.
	var sent struct {
		Artifact deliveredArtifact `json:"artifact"`
	}
	answer := taskTool(t, d, main, "notify_user", map[string]any{"content": "Checked report", "artifactId": published.ID, "version": published.Version, "channel": "telegram", "final": false})
	decodeTool(t, strings.Replace(answer, "Queued via Outbox: ", "", 1), &sent)
	if sent.Artifact.ID != published.ID || sent.Artifact.Version != 1 || sent.Artifact.URL != published.URL {
		t.Fatalf("result artifact = %+v", sent.Artifact)
	}

	// Then Telegram gets the checked bytes.
	media := nextTelegramMedia(t, tg.mediaSent)
	if media.Name != "report.txt" || media.Body != "checked bytes" {
		t.Fatalf("Telegram attachment = %+v", media)
	}
	if got := listArtifacts(t, d, "default"); len(got) != 1 || got[0].Version != 1 {
		t.Fatalf("send changed the Artifacts: %+v", got)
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
	decodeTool(t, taskTool(t, d, later, "artifact_list", map[string]any{"query": "out"}), &found)
	if len(found) != 1 || found[0].ID != first.ID {
		t.Fatalf("artifact_list = %+v", found)
	}
	var got struct {
		Path    string `json:"path"`
		Version int    `json:"version"`
	}
	decodeTool(t, taskTool(t, d, later, "artifact_get", map[string]any{"ref": first.ID}), &got)
	if body, err := os.ReadFile(filepath.Join(data, "agents", "default", "workspace", got.Path)); err != nil || string(body) != "# Week 1\n" || got.Version != 1 {
		t.Fatalf("copy %+v = %q, %v", got, body, err)
	}
	telegramSource(t, data, "out.md", []byte("# Week 2\n"))
	var next deliveredArtifact
	decodeTool(t, taskTool(t, d, later, "artifact_publish", map[string]any{"path": "out.md", "artifactId": first.ID}), &next)

	// Then the Artifact has version 2, and the first Version is unchanged.
	if next.ID != first.ID || next.Version != 2 {
		t.Fatalf("next = %+v", next)
	}
	if _, body := readArtifactURL(t, d, first.URL); string(body) != "# Week 1\n" {
		t.Fatalf("version 1 = %q", body)
	}
}

func TestUserParentReadsOnlyItsDirectChildsVersionInAnotherBot(t *testing.T) {
	t.Parallel()
	// Given a child Session of another Bot that published a report.
	s := startBots(t)
	writeFile(t, filepath.Join(s.dir, "agents", s.b.ID, "workspace", "report.md"), "# Child report\n")
	parent := s.session("default")
	var other apiBot
	s.d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other", "provider": "faux", "modelId": "section", "thinkingLevel": "off"}, &other, http.StatusCreated)
	if status, body := s.d.reload(t); status != http.StatusOK {
		t.Fatalf("reload: %d %s", status, body)
	}
	stranger := s.session(other.ID)
	parent.newChild(map[string]any{"bot": "Coder", "title": "Files", "message": `artifact_publish {"path":"report.md"}`, "provider": "faux", "modelId": "tool"})
	waitResults(t, s.conn, parent.id, 1)
	first := listArtifacts(t, s.d, s.b.ID)[0]
	url := first.URL
	// A later Version from another Session of that Bot is not a Version of the child.
	var next deliveredArtifact
	decodeTool(t, strings.Replace(s.session(s.b.ID).call("artifact_publish", map[string]any{"path": "report.md", "artifactId": first.ID}), "spawn: ", "tool: ", 1), &next)

	// When the parent reads that Version URL, it gets a copy in its own Workspace.
	answer := parent.call("artifact_get", map[string]any{"ref": url})
	var got struct {
		Path string `json:"path"`
	}
	decodeTool(t, strings.Replace(answer, "spawn: ", "tool: ", 1), &got)
	got.Path = strings.TrimSpace(got.Path)
	if body, err := os.ReadFile(filepath.Join(s.dir, "agents", "default", "workspace", got.Path)); err != nil || string(body) != "# Child report\n" {
		t.Fatalf("parent copy %q = %q, %v", got.Path, body, err)
	}
	// And a Bot that is not its parent cannot read it.
	if denied := stranger.call("artifact_get", map[string]any{"ref": url}); !strings.Contains(denied, "not found") {
		t.Fatalf("stranger answer = %q", denied)
	}
	if denied := parent.call("artifact_get", map[string]any{"ref": next.URL}); !strings.Contains(denied, "not found") {
		t.Fatalf("parent read a Version from a different Session: %q", denied)
	}
	if denied := parent.call("artifact_get", map[string]any{"ref": url, "version": next.Version}); !strings.Contains(denied, "exact Version URL") {
		t.Fatalf("parent overrode the linked Version: %q", denied)
	}
	archiveCoder(t, s.d)
	if denied := parent.call("artifact_get", map[string]any{"ref": url}); !strings.Contains(denied, "not found") {
		t.Fatalf("parent read a Version from an archived Bot: %q", denied)
	}
}
