package app_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/mcptest"
)

func TestUserInspectsOnlySafeActiveSnapshots(t *testing.T) {
	t.Parallel()
	// Given a real transcript containing private text and a changed tool catalog.
	dir := t.TempDir()
	const marker = "PRIVATE_INSPECTOR_FIXTURE"
	srv := httptest.NewServer(&mcptest.Server{Dir: t.TempDir(), MetaSecret: marker})
	defer srv.Close()
	seedMCP(t, dir, "default", map[string]any{"gmail": map[string]any{"type": "http", "url": srv.URL + "/mcp"}})
	d := startDex(t, dir, "")
	d.must(t, http.MethodPut, "/api/bots/default", apiBot{Name: "Dex", Provider: "faux", ModelID: "tool", Instructions: marker}, nil)
	writeFile(t, filepath.Join(dir, "memory", "MEMORY.md"), marker)
	id := d.newSession(t).ID
	waitAnswer(t, d, d.send(t, id, `tool_search {"query":"mcp__gmail__foo_bar","limit":1}`))
	details := func(botID string, id int64) string {
		return fmt.Sprintf("/api/bots/%s/sessions/%d/context/details", botID, id)
	}
	path := details("default", id)
	dream := sessionFixture(t, d, "chat:dream-inspect", 1)
	if _, err := sessionDB(t, d).ExecContext(t.Context(), "INSERT INTO submissions (id,session_id,content,attachments,source,status,created_at) VALUES ('inspect-dream',?,'x','[]','dream','done',1)", dream); err != nil {
		t.Fatal(err)
	}
	var project bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]string{"name": "Inspect"}, &project, http.StatusCreated)
	// When authentication is disabled the ordinary report still works.
	d.must(t, http.MethodGet, strings.TrimSuffix(path, "/details"), nil, nil, http.StatusOK)
	d.must(t, http.MethodGet, path, nil, nil, http.StatusForbidden)
	d.stop()
	const token = "synthetic-inspector-owner"
	d = startDexWith(t, app.Config{DataDir: dir, Token: token})
	for _, value := range []string{"", "wrong", "dex_at_fixture"} {
		if got := d.request(t, http.MethodGet, path, "", map[string]string{"Authorization": "Bearer " + value}); got.StatusCode != http.StatusUnauthorized {
			t.Errorf("unverified request: %d", got.StatusCode)
		}
	}
	owner := map[string]string{"Authorization": "Bearer " + token}
	for _, denied := range []string{details("coordinator", id), details("default", project.MainSessionID), details("default", dream)} {
		if got := d.request(t, http.MethodGet, denied, "", owner); got.StatusCode != http.StatusNotFound {
			t.Errorf("wrong scope: %d", got.StatusCode)
		}
	}
	if got := d.request(t, http.MethodGet, details("coordinator", project.MainSessionID), "", owner); got.StatusCode != http.StatusOK {
		t.Errorf("project: %d", got.StatusCode)
	}
	eventually(t, "native model discovery", func() (bool, any) {
		status := d.request(t, http.MethodGet, strings.TrimSuffix(path, "/details"), "", owner).StatusCode
		return status == http.StatusOK, status
	})
	// Then a verified Owner sees the public constant, never the private text or schema.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, d.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "dex_session", Value: token})
	res, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	var out api.ContextDetails
	if err != nil || res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" || json.Unmarshal(raw, &out) != nil || len(out.Snapshots) < 2 {
		t.Fatalf("status=%d snapshots=%d", res.StatusCode, len(out.Snapshots))
	}
	for _, private := range []string{marker, dir, "parameters", "properties", "description"} {
		if strings.Contains(string(raw), private) {
			t.Error("private data returned")
		}
	}
	latest := out.Snapshots[0]
	if !strings.Contains(string(raw), "MCP tool") || !strings.Contains(string(raw), "onDemand") || latest.SchemaTokens <= 0 || latest.SystemTokens <= 0 || len(latest.Tools) == 0 || latest.AfterInput == nil || !strings.Contains(string(raw), "Never save secrets") || !strings.Contains(string(raw), `"repeated":true`) {
		t.Error("missing estimates, input, repeated section or public guide")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.srv.Client().Jar = jar
	d.must(t, http.MethodPost, "/api/session", map[string]string{"token": token}, nil, http.StatusNoContent)
	registerCLIProvider(t, d)
	cli := newMachineCLISession(t, d, "", t.TempDir())
	var external api.ContextDetails
	d.must(t, http.MethodGet, details("default", cli), nil, &external)
	if !external.External || len(external.Snapshots) != 0 {
		t.Error("CLI details should be unknown")
	}
}
