package app_test

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type deliveredArtifact struct {
	ID        string `json:"id"`
	Version   int    `json:"version"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	URL       string `json:"url"`
	BotID     string `json:"botId"`
	SessionID int64  `json:"sessionId"`
}

func artifactPath(id string) string { return "/api/artifacts/" + id }

// legacyArtifactPath is the link that Dex shipped before Versions.
func legacyArtifactPath(botID, name string) string {
	return "/api/bots/" + botID + "/artifacts/" + url.PathEscape(name)
}

func listArtifacts(t *testing.T, d *dex, botID string) []deliveredArtifact {
	t.Helper()
	var out struct {
		Artifacts []deliveredArtifact `json:"artifacts"`
	}
	d.must(t, http.MethodGet, "/api/artifacts?botId="+url.QueryEscape(botID), nil, &out)
	return out.Artifacts
}

// artifactNamed returns the Artifact of a Bot with this label.
func artifactNamed(t *testing.T, d *dex, botID, name string) deliveredArtifact {
	t.Helper()
	for _, item := range listArtifacts(t, d, botID) {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("bot %s has no artifact %q: %+v", botID, name, listArtifacts(t, d, botID))
	return deliveredArtifact{}
}

func readArtifact(t *testing.T, d *dex, botID, name string) (http.Header, []byte) {
	t.Helper()
	return readArtifactURL(t, d, artifactNamed(t, d, botID, name).URL)
}

func readArtifactURL(t *testing.T, d *dex, path string) (http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, d.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := *d.srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("file: status=%d body=%s err=%v", response.StatusCode, body, err)
	}
	return response.Header, body
}

func deliverArtifact(t *testing.T, d *dex, sessionID int64, path string) deliveredArtifact {
	t.Helper()
	answer := taskTool(t, d, sessionID, "artifact_publish", map[string]any{"path": path})
	var out deliveredArtifact
	if !strings.HasPrefix(answer, "tool: ") {
		t.Fatalf("delivery: %s", answer)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(answer, "tool: ")), &out); err != nil {
		t.Fatalf("delivery: %s: %v", answer, err)
	}
	return out
}

func TestUserManagesArtifactVersions(t *testing.T) {
	t.Parallel()
	// Given a bot with a workspace source.
	data := t.TempDir()
	d := startDex(t, data, "")
	session := d.newSession(t).ID
	source := filepath.Join(data, "agents", "default", "workspace", "report.md")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("# Original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// When one Session publishes the same workspace path twice and the Owner renames it.
	first := deliverArtifact(t, d, session, "report.md")
	if err := os.WriteFile(source, []byte("source changed"), 0600); err != nil {
		t.Fatal(err)
	}
	second := deliverArtifact(t, d, session, "report.md")
	if first.ID == "" || first.ID != second.ID || first.Version != 1 || second.Version != 2 {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
	d.must(t, http.MethodPatch, artifactPath(first.ID), map[string]string{"name": "renamed.md"}, nil)

	// Then the list shows the new label and both links still open their original bytes.
	rows := listArtifacts(t, d, "default")
	if len(rows) != 1 || rows[0].ID != first.ID || rows[0].Name != "renamed.md" || rows[0].Version != 2 {
		t.Fatalf("list=%+v", rows)
	}
	for path, want := range map[string]string{first.URL: "# Original\n", second.URL: "source changed"} {
		headers, body := readArtifactURL(t, d, path)
		if string(body) != want || headers.Get("X-Content-Type-Options") != "nosniff" || headers.Get("Content-Security-Policy") != "sandbox allow-scripts; connect-src 'none'; form-action 'none'" {
			t.Fatalf("%s: headers=%v body=%q", path, headers, body)
		}
	}
	for _, name := range []string{"", "..", "../escape", `a\b`, "bad\nname", strings.Repeat("a", 256)} {
		d.must(t, http.MethodPatch, artifactPath(first.ID), map[string]string{"name": name}, nil, http.StatusBadRequest)
	}
	d.must(t, http.MethodDelete, artifactPath(first.ID), nil, nil)
	d.must(t, http.MethodGet, second.URL, nil, nil, http.StatusNotFound)
	if body, err := os.ReadFile(source); err != nil || string(body) != "source changed" {
		t.Fatalf("source=%q err=%v", body, err)
	}
}

func TestUserPublishesFromTheBotWorkspaceWithANativeWorkdir(t *testing.T) {
	t.Parallel()
	// Given a native Session with different files at the same relative path.
	data, cwd := t.TempDir(), t.TempDir()
	d := startDex(t, data, "")
	id := d.newSession(t).ID
	d.must(t, http.MethodPut, workdirURL(id), map[string]string{"cwd": cwd}, nil)
	writeFile(t, filepath.Join(cwd, "report.md"), "session copy")
	writeFile(t, filepath.Join(data, "agents", "default", "workspace", "report.md"), "workspace copy")

	// When the Agent looks up publication and reads the file without runnerId.
	hint := taskTool(t, d, id, "tool_search", map[string]any{"query": "artifact_publish", "limit": 1})
	if !strings.Contains(hint, "Native Sessions always publish from the Bot workspace") || !strings.Contains(hint, "Only in Connected CLI") {
		t.Errorf("missing native and CLI root distinction: %s", hint)
	}
	if got := taskTool(t, d, id, "runner_read", map[string]string{"path": "report.md"}); !strings.Contains(got, "session copy") {
		t.Fatalf("native runner_read: %q", got)
	}

	// Then publication still takes the bytes from the Bot workspace.
	published := deliverArtifact(t, d, id, "report.md")
	if _, body := readArtifactURL(t, d, published.URL); string(body) != "workspace copy" {
		t.Fatalf("published %q, want workspace copy", body)
	}
}
